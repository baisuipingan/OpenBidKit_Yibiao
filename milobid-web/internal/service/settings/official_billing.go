package settings

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const officialRechargePath = "/anonymous/yibiao/recharge"

var officialOrderID = regexp.MustCompile("^[A-Za-z0-9_-]{1,80}$")
var officialNumericID = regexp.MustCompile("^[1-9][0-9]{0,19}$")
var officialRedeemCode = regexp.MustCompile(`^[A-Z0-9_-]{1,64}$`)

type OfficialBilling struct {
	service  *Service
	session  *officialSession
	tenantID uuid.UUID
}

func (s *Service) OfficialBilling(ctx context.Context, tenantID, userID string) (*OfficialBilling, error) {
	session, err := s.readOfficialSession(ctx, s.pool, tenantID)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, ErrOfficialLoginRequired
	}
	if session.owner.String() != userID {
		return nil, ErrOfficialAccountOwner
	}
	session, err = s.ensureOfficialSession(ctx, tenantID, session)
	if err != nil {
		return nil, err
	}
	if session == nil || !s.validOfficialSession(session) || session.owner.String() != userID {
		return nil, ErrOfficialLoginRequired
	}
	return &OfficialBilling{service: s, session: session, tenantID: uuid.MustParse(tenantID)}, nil
}

func (b *OfficialBilling) request(ctx context.Context, method, path string, payload, result any) error {
	err := b.service.official.request(ctx, method, path, b.session, payload, result)
	if !errors.Is(err, ErrOfficialLoginRequired) {
		return err
	}
	if b.session.isAnonymous() {
		// Recover the token for the next call. Replaying a billing mutation could duplicate it.
		if _, refreshErr := b.service.RefreshOfficialBalance(ctx, b.tenantID.String(), b.session.owner.String()); refreshErr == nil {
			return errors.New("官方账号已重新连接，请重试")
		}
		return errors.New("官方匿名账号暂时无法连接，请刷新余额后重试")
	}
	// Use the same session lock as bind and refresh to avoid deleting a replaced session.
	_, _ = b.service.updateOfficialAccount(ctx, b.tenantID.String(), b.session.owner.String(), func(tx pgx.Tx, current *officialSession) (*officialSession, error) {
		if current == nil || current.revision != b.session.revision {
			return nil, nil
		}
		_, err := tx.Exec(ctx, `DELETE FROM official_account_sessions WHERE tenant_id=$1 AND revision=$2`, b.tenantID, b.session.revision)
		return nil, err
	})
	return err
}

func (b *OfficialBilling) RedeemCode(ctx context.Context, code string) (string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if !officialRedeemCode.MatchString(code) {
		return "", errors.New("兑换码只能包含 1～64 位字母、数字、下划线和横线")
	}
	if b.session.State.IdentityType == nil || *b.session.State.IdentityType != "email" {
		return "", errors.New("请先登录官方邮箱账户")
	}
	var reply struct {
		PointValue json.Number `json:"pointValue"`
	}
	if err := b.request(ctx, http.MethodPost, "/yibiao/redeem", map[string]string{"code": code}, &reply); err != nil {
		return "", err
	}
	if reply.PointValue == "" {
		return "", errors.New("官方服务未返回兑换点数，请刷新余额确认兑换结果")
	}
	return reply.PointValue.String(), nil
}

type officialPage[T any] struct {
	Current int64 `json:"current"`
	Size    int64 `json:"size"`
	Total   int64 `json:"total"`
	Records []T   `json:"records"`
}

func (p *officialPage[T]) UnmarshalJSON(data []byte) error {
	var source struct {
		Current json.Number `json:"current"`
		Size    json.Number `json:"size"`
		Total   json.Number `json:"total"`
		Records []T         `json:"records"`
	}
	if err := json.Unmarshal(data, &source); err != nil {
		return err
	}
	current, e1 := source.Current.Int64()
	size, e2 := source.Size.Int64()
	total, e3 := source.Total.Int64()
	if e1 != nil || e2 != nil || e3 != nil || current < 1 || size < 1 || total < 0 || total > 1<<53-1 || source.Records == nil {
		return errors.New("官方服务的分页结果不完整")
	}
	*p = officialPage[T]{Current: current, Size: size, Total: total, Records: source.Records}
	return nil
}

func (b *OfficialBilling) pagePath(path string, current int, source string) (string, error) {
	if current < 1 || current > 1000000 {
		return "", errors.New("无效的页码")
	}
	query := url.Values{"current": {strconv.Itoa(current)}, "size": {"5"}}
	if source != "" {
		known := false
		for _, item := range b.session.State.Sources {
			if item.ID == source {
				known = true
				break
			}
		}
		if !known || !officialNumericID.MatchString(source) {
			return "", errors.New("请选择当前账户的历史来源")
		}
		query.Set("sourceAccountId", source)
	}
	return path + "?" + query.Encode(), nil
}

type officialConsumeWire struct {
	ID             json.Number `json:"id"`
	RequestNo      *string     `json:"requestNo"`
	AIType         *string     `json:"aiType"`
	ConsumePoint   json.Number `json:"consumePoint"`
	AvailableAfter json.Number `json:"availableAfter"`
	CreateTime     string      `json:"createTime"`
}

type officialConsumeView struct {
	ID             string  `json:"id"`
	RequestNo      *string `json:"requestNo"`
	AIType         *string `json:"aiType"`
	ConsumePoint   string  `json:"consumePoint"`
	AvailableAfter *string `json:"availableAfter"`
	CreateTime     string  `json:"createTime"`
}

func (b *OfficialBilling) Transactions(ctx context.Context, current int, source string) (any, error) {
	path, err := b.pagePath("/anonymous/yibiao/finance/consumptions", current, source)
	if err != nil {
		return nil, err
	}
	var page officialPage[officialConsumeWire]
	if err := b.request(ctx, http.MethodGet, path, nil, &page); err != nil {
		return nil, err
	}
	records := make([]officialConsumeView, 0, len(page.Records))
	for _, item := range page.Records {
		record := officialConsumeView{ID: item.ID.String(), RequestNo: item.RequestNo, AIType: item.AIType, ConsumePoint: item.ConsumePoint.String(), CreateTime: item.CreateTime}
		if item.AvailableAfter != "" {
			balance := item.AvailableAfter.String()
			record.AvailableAfter = &balance
		}
		records = append(records, record)
	}
	return officialPage[officialConsumeView]{Current: page.Current, Size: page.Size, Total: page.Total, Records: records}, nil
}

type officialProduct struct {
	ID            json.Number `json:"id"`
	Name          string      `json:"name"`
	PayAmountFen  json.Number `json:"payAmountFen"`
	RechargePoint json.Number `json:"rechargePoint"`
}

type officialProductView struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	PayAmountFen  string `json:"payAmountFen"`
	RechargePoint string `json:"rechargePoint"`
}

func (b *OfficialBilling) RechargeOptions(ctx context.Context) (any, error) {
	var items []officialProduct
	if err := b.request(ctx, http.MethodGet, officialRechargePath+"/products", nil, &items); err != nil {
		return nil, err
	}
	options := make([]officialProductView, 0, len(items))
	for _, item := range items {
		options = append(options, officialProductView{ID: item.ID.String(), Name: item.Name, PayAmountFen: item.PayAmountFen.String(), RechargePoint: item.RechargePoint.String()})
	}
	return options, nil
}

type officialOrderWire struct {
	OrderNo       string      `json:"orderNo"`
	ProductName   string      `json:"productNameSnapshot"`
	PayAmountFen  json.Number `json:"payAmountFen"`
	RechargePoint json.Number `json:"rechargePoint"`
	Status        string      `json:"status"`
	RefundStatus  string      `json:"refundStatus"`
	CreateTime    string      `json:"createTime"`
	PaidTime      *string     `json:"paidTime"`
}

type OfficialRechargeOrder struct {
	OrderNo       string  `json:"orderNo"`
	ProductName   string  `json:"productName"`
	PayAmountFen  string  `json:"payAmountFen"`
	RechargePoint string  `json:"rechargePoint"`
	Status        string  `json:"status"`
	RefundStatus  string  `json:"refundStatus"`
	CreateTime    string  `json:"createTime"`
	PaidTime      *string `json:"paidTime"`
	QRCode        *string `json:"qrCode"`
}

func (wire officialOrderWire) view() (OfficialRechargeOrder, error) {
	if !officialOrderID.MatchString(wire.OrderNo) || wire.Status != "WAITING" && wire.Status != "PAID" && wire.Status != "CLOSED" {
		return OfficialRechargeOrder{}, errors.New("官方服务返回的订单状态无效")
	}
	if wire.ProductName == "" {
		wire.ProductName = "自定义充值"
	}
	if wire.RefundStatus == "" {
		wire.RefundStatus = "NONE"
	}
	return OfficialRechargeOrder{
		OrderNo: wire.OrderNo, ProductName: wire.ProductName, PayAmountFen: wire.PayAmountFen.String(), RechargePoint: wire.RechargePoint.String(),
		Status: wire.Status, RefundStatus: wire.RefundStatus, CreateTime: wire.CreateTime, PaidTime: wire.PaidTime,
	}, nil
}

func (b *OfficialBilling) RechargeOrders(ctx context.Context, current int, source string) (any, error) {
	path, err := b.pagePath(officialRechargePath+"/orders", current, source)
	if err != nil {
		return nil, err
	}
	var page officialPage[officialOrderWire]
	if err := b.request(ctx, http.MethodGet, path, nil, &page); err != nil {
		return nil, err
	}
	records := make([]OfficialRechargeOrder, 0, len(page.Records))
	for _, item := range page.Records {
		order, err := item.view()
		if err != nil {
			return nil, err
		}
		records = append(records, order)
	}
	return officialPage[OfficialRechargeOrder]{Current: page.Current, Size: page.Size, Total: page.Total, Records: records}, nil
}

func (b *OfficialBilling) RechargeOrder(ctx context.Context, orderNo string) (OfficialRechargeOrder, error) {
	if !officialOrderID.MatchString(orderNo) {
		return OfficialRechargeOrder{}, errors.New("无效的订单号")
	}
	var wire officialOrderWire
	if err := b.request(ctx, http.MethodGet, officialRechargePath+"/orders/"+orderNo, nil, &wire); err != nil {
		return OfficialRechargeOrder{}, err
	}
	order, err := wire.view()
	if err == nil && order.OrderNo == orderNo {
		b.updatePaymentCode(ctx, &order)
	}
	return order, err
}

func (b *OfficialBilling) CreateRechargeOrder(ctx context.Context, productID string) (OfficialRechargeOrder, error) {
	if !officialNumericID.MatchString(productID) {
		return OfficialRechargeOrder{}, errors.New("无效的充值套餐编号")
	}
	var result struct {
		Order  officialOrderWire `json:"order"`
		QRCode *string           `json:"qrCode"`
	}
	payload := map[string]json.Number{"productId": json.Number(productID)}
	if err := b.request(ctx, http.MethodPost, officialRechargePath+"/orders", payload, &result); err != nil {
		return OfficialRechargeOrder{}, err
	}
	order, err := result.Order.view()
	if err == nil && order.Status == "WAITING" {
		order.QRCode = result.QRCode
		b.updatePaymentCode(ctx, &order)
	}
	return order, err
}

func (b *OfficialBilling) CloseRechargeOrder(ctx context.Context, orderNo string) (OfficialRechargeOrder, error) {
	if !officialOrderID.MatchString(orderNo) {
		return OfficialRechargeOrder{}, errors.New("无效的订单号")
	}
	err := b.request(ctx, http.MethodPost, officialRechargePath+"/orders/"+orderNo+"/close", nil, nil)
	if errors.Is(err, ErrOfficialLoginRequired) {
		return OfficialRechargeOrder{}, err
	}
	order, readErr := b.RechargeOrder(ctx, orderNo)
	if err != nil {
		return order, err
	}
	return order, readErr
}

type OfficialInvoiceApplication struct {
	Status       string  `json:"status"`
	MailStatus   string  `json:"mailStatus"`
	RejectReason *string `json:"rejectReason"`
	Version      int64   `json:"version"`
}

func (b *OfficialBilling) InvoiceApplication(ctx context.Context, orderNo string) (*OfficialInvoiceApplication, error) {
	if !officialOrderID.MatchString(orderNo) {
		return nil, errors.New("无效的订单号")
	}
	var result *struct {
		Status       string      `json:"status"`
		MailStatus   string      `json:"mailStatus"`
		RejectReason *string     `json:"rejectReason"`
		Version      json.Number `json:"version"`
	}
	if err := b.request(ctx, http.MethodGet, "/yibiao/recharge/orders/"+orderNo+"/invoice", nil, &result); err != nil || result == nil {
		return nil, err
	}
	version, err := result.Version.Int64()
	if err != nil || version < 0 || version > 1<<53-1 {
		return nil, errors.New("官方服务返回的开票申请版本无效")
	}
	return &OfficialInvoiceApplication{Status: result.Status, MailStatus: result.MailStatus, RejectReason: result.RejectReason, Version: version}, nil
}

type OfficialInvoiceInput struct {
	TitleType     string `json:"titleType"`
	InvoiceTitle  string `json:"invoiceTitle"`
	TaxpayerNo    string `json:"taxpayerNo"`
	ReceiverEmail string `json:"receiverEmail"`
	Version       *int64 `json:"version,omitempty"`
}

func (b *OfficialBilling) CreateInvoiceApplication(ctx context.Context, orderNo string, input OfficialInvoiceInput) error {
	input.InvoiceTitle = strings.TrimSpace(input.InvoiceTitle)
	input.TaxpayerNo = strings.TrimSpace(input.TaxpayerNo)
	email, err := normalizeOfficialEmail(input.ReceiverEmail)
	if !officialOrderID.MatchString(orderNo) || err != nil || input.InvoiceTitle == "" || len([]rune(input.InvoiceTitle)) > 200 || len(input.TaxpayerNo) > 64 {
		return errors.New("开票申请信息不完整")
	}
	if input.TitleType == "PERSONAL" {
		input.TaxpayerNo = ""
	} else if input.TitleType != "ENTERPRISE" || input.TaxpayerNo == "" {
		return errors.New("请选择有效的抬头类型并填写企业税号")
	}
	if input.Version != nil && (*input.Version < 0 || *input.Version > 1<<53-1) {
		return errors.New("无效的开票申请版本")
	}
	input.ReceiverEmail = email
	return b.request(ctx, http.MethodPost, "/yibiao/recharge/orders/"+orderNo+"/invoice", input, nil)
}

type OfficialInvoiceInfo struct {
	TitleType string `json:"titleType"`
	Buyer     string `json:"buyer"`
	TaxNumber string `json:"taxNumber"`
	Email     string `json:"email"`
}

func (s *Service) OfficialInvoiceInfo(ctx context.Context, tenantID, userID string) (OfficialInvoiceInfo, error) {
	info := OfficialInvoiceInfo{TitleType: "enterprise"}
	var encoded *string
	err := s.pool.QueryRow(ctx, `SELECT settings->>'official_invoice_info' FROM users WHERE tenant_id=$1 AND id=$2`, tenantID, userID).Scan(&encoded)
	if err != nil || encoded == nil {
		return info, err
	}
	encrypted, err := base64.StdEncoding.DecodeString(*encoded)
	if err != nil {
		return info, err
	}
	payload, err := s.cipher.Decrypt(encrypted)
	if err != nil {
		return info, err
	}
	err = json.Unmarshal([]byte(payload), &info)
	return info, err
}

func (s *Service) SaveOfficialInvoiceInfo(ctx context.Context, tenantID, userID string, info OfficialInvoiceInfo) error {
	info.Buyer, info.TaxNumber, info.Email = strings.TrimSpace(info.Buyer), strings.TrimSpace(info.TaxNumber), strings.TrimSpace(info.Email)
	if info.TitleType == "individual" {
		info.TaxNumber = ""
	} else if info.TitleType != "enterprise" {
		return errors.New("请选择正确的开票抬头类型")
	}
	if len([]rune(info.Buyer)) > 200 || len(info.TaxNumber) > 64 {
		return errors.New("购买方名称或税号过长")
	}
	if info.Email != "" {
		if _, err := normalizeOfficialEmail(info.Email); err != nil {
			return err
		}
	}
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	encrypted, err := s.cipher.Encrypt(string(data))
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE users SET settings=jsonb_set(settings,'{official_invoice_info}',to_jsonb($3::text),true),updated_at=now() WHERE tenant_id=$1 AND id=$2`, tenantID, userID, base64.StdEncoding.EncodeToString(encrypted))
	return err
}
