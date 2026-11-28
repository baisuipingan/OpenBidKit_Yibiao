package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/store"
)

// Credential 处理租户级资信库。
type Credential struct {
	pool     *pgxpool.Pool
	q        *store.Queries
	uploads  *upload.Service
	assets   *artifact.Service
	settings *settings.Service
}

func NewCredential(pool *pgxpool.Pool, uploads *upload.Service, assets *artifact.Service, settingsSvc *settings.Service) *Credential {
	return &Credential{pool: pool, q: store.New(pool), uploads: uploads, assets: assets, settings: settingsSvc}
}

type credentialKind struct {
	kind    string
	owner   string
	idField string
	route   string
}

var credentialRecordKinds = []credentialKind{
	{"certificate", "certificate", "certificateId", "certificate"},
	{"employee", "employee", "employeeId", "employee"},
	{"project", "project", "projectId", "project"},
	{"material", "other", "materialId", "other-material"},
}

var credentialImageKind = credentialKind{kind: "image", idField: "imageId"}

func (c *Credential) Register(g *echo.Group) {
	g.POST("/credential-library/load", c.Load)
	g.POST("/credential-library/save-profile", c.SaveProfile)
	g.POST("/credential-library/add-profile-images", c.AddProfileImages)
	g.POST("/credential-library/delete-image", c.deleteHandler(credentialImageKind))
	for _, kind := range credentialRecordKinds {
		g.POST("/credential-library/save-"+kind.route, c.saveHandler(kind))
		g.POST("/credential-library/delete-"+kind.route, c.deleteHandler(kind))
	}
	g.POST("/credential-library/import-test-data", c.ImportTestData, middleware.RequireAdministrator)
}

type credentialSnapshot struct {
	Profile        map[string]any   `json:"profile"`
	Certificates   []map[string]any `json:"certificates"`
	Employees      []map[string]any `json:"employees"`
	Projects       []map[string]any `json:"projects"`
	OtherMaterials []map[string]any `json:"otherMaterials"`
	Images         []map[string]any `json:"images"`
}

func (c *Credential) Load(e echo.Context) error {
	tenantID, err := tenantUUID(e)
	if err != nil {
		return err
	}
	ctx := e.Request().Context()
	tx, err := c.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return httpx.Internal(err)
	}
	defer tx.Rollback(ctx)
	snapshot, err := buildCredentialSnapshot(ctx, c.q.WithTx(tx), tenantID)
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(e, snapshot)
}

func buildCredentialSnapshot(ctx context.Context, q *store.Queries, tenantID uuid.UUID) (*credentialSnapshot, error) {
	snapshot := &credentialSnapshot{
		Profile: map[string]any{}, Certificates: []map[string]any{},
		Employees: []map[string]any{}, Projects: []map[string]any{},
		OtherMaterials: []map[string]any{}, Images: []map[string]any{},
	}
	profile, err := q.GetCredentialProfile(ctx, tenantID)
	if err == nil {
		if err := json.Unmarshal(profile.Data, &snapshot.Profile); err != nil {
			return nil, err
		}
		if snapshot.Profile == nil {
			snapshot.Profile = map[string]any{}
		}
		snapshot.Profile["createdAt"] = profile.CreatedAt
		snapshot.Profile["updatedAt"] = profile.UpdatedAt
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	destinations := []*[]map[string]any{&snapshot.Certificates, &snapshot.Employees, &snapshot.Projects, &snapshot.OtherMaterials, &snapshot.Images}
	for index, kind := range append(credentialRecordKinds, credentialImageKind) {
		items, err := q.ListCredentialItems(ctx, store.ListCredentialItemsParams{TenantID: tenantID, Kind: kind.kind})
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			var data map[string]any
			if err := json.Unmarshal(item.Data, &data); err != nil {
				return nil, err
			}
			if data == nil {
				continue
			}
			if record, ok := data["record"].(map[string]any); ok {
				data = record
			}
			if kind.kind == credentialImageKind.kind {
				assetID, _ := data["assetId"].(string)
				if _, err := uuid.Parse(assetID); err != nil {
					continue
				}
				data["relativePath"] = assetID
				data["assetUrl"] = "/api/assets/" + assetID + "/download?inline=1"
				data["sortOrder"] = item.SortOrder
			}
			data[kind.idField] = item.ID.String()
			data["createdAt"] = item.CreatedAt
			data["updatedAt"] = item.UpdatedAt
			*destinations[index] = append(*destinations[index], data)
		}
	}
	return snapshot, nil
}

type credentialWrite struct {
	ctx      context.Context
	tx       pgx.Tx
	q        *store.Queries
	assets   *artifact.Service
	owner    upload.Owner
	tenantID uuid.UUID
}

func (c *Credential) mutate(e echo.Context, operation func(credentialWrite) error) (*credentialSnapshot, error) {
	tenantID, err := tenantUUID(e)
	if err != nil {
		return nil, err
	}
	ctx := e.Request().Context()
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	assets, cleanup := c.assets.WithTrackedTx(tx)
	commitRolledBack := false
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if tx.Rollback(cleanupCtx) == nil || commitRolledBack {
			cleanup(cleanupCtx)
		}
	}()

	// Lock the profile row for all credential writes, including first-time inserts.
	if _, err := tx.Exec(ctx, "INSERT INTO credential_profiles (tenant_id) VALUES ($1) ON CONFLICT (tenant_id) DO NOTHING", tenantID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SELECT 1 FROM credential_profiles WHERE tenant_id = $1 FOR UPDATE", tenantID); err != nil {
		return nil, err
	}
	write := credentialWrite{ctx, tx, c.q.WithTx(tx), assets, requestUploadOwner(e), tenantID}
	if err := operation(write); err != nil {
		return nil, err
	}
	snapshot, err := buildCredentialSnapshot(ctx, write.q, tenantID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		commitRolledBack = errors.Is(err, pgx.ErrTxCommitRollback)
		return nil, err
	}
	return snapshot, nil
}

func (c *Credential) SaveProfile(e echo.Context) error {
	var patch map[string]any
	if err := e.Bind(&patch); err != nil || patch == nil {
		return httpx.BadRequest("请求体格式错误")
	}
	delete(patch, "createdAt")
	delete(patch, "updatedAt")
	raw, err := json.Marshal(patch)
	if err != nil {
		return httpx.Internal(err)
	}
	snapshot, err := c.mutate(e, func(write credentialWrite) error {
		_, err := write.tx.Exec(write.ctx,
			"UPDATE credential_profiles SET data = data || $2::jsonb, updated_at = now() WHERE tenant_id = $1", write.tenantID, raw)
		return err
	})
	return credentialResponse(e, snapshot, err, false)
}

type credentialNewImage struct {
	FieldKey   string `json:"fieldKey"`
	FilePath   string `json:"filePath"`
	CustomName string `json:"customName"`
}

type credentialSaveRequest struct {
	Record           map[string]any       `json:"record"`
	NewImages        []credentialNewImage `json:"newImages"`
	RemovedImageIDs  []string             `json:"removedImageIds"`
	ImageNameUpdates []struct {
		ID   string `json:"imageId"`
		Name string `json:"customName"`
	} `json:"imageNameUpdates"`
}

func (c *Credential) saveHandler(kind credentialKind) echo.HandlerFunc {
	return func(e echo.Context) error {
		var req credentialSaveRequest
		if err := e.Bind(&req); err != nil || req.Record == nil {
			return httpx.BadRequest("缺少资信记录")
		}
		itemID, _ := req.Record[kind.idField].(string)
		delete(req.Record, kind.idField)
		delete(req.Record, "createdAt")
		delete(req.Record, "updatedAt")
		data, err := json.Marshal(req.Record)
		if err != nil {
			return httpx.Internal(err)
		}
		images, err := c.prepareImages(requestUploadOwner(e), kind.owner, req.NewImages)
		if err != nil {
			return err
		}
		snapshot, err := c.mutate(e, func(write credentialWrite) error {
			id, err := write.saveRecord(kind.kind, itemID, data)
			if err != nil {
				return err
			}
			removed := make(map[string]bool)
			for _, imageID := range req.RemovedImageIDs {
				if err := write.deleteImage(imageID, kind.owner, id); err != nil {
					return err
				}
				removed[imageID] = true
			}
			for _, update := range req.ImageNameUpdates {
				if !removed[update.ID] {
					if err := write.renameImage(update.ID, kind.owner, id, update.Name); err != nil {
						return err
					}
				}
			}
			return write.saveImages(kind.owner, id, images)
		})
		return credentialResponse(e, snapshot, err, true)
	}
}

func (w credentialWrite) saveRecord(kind, rawID string, data []byte) (string, error) {
	if rawID == "" {
		item, err := w.createItem(kind, data)
		return item.ID.String(), err
	}
	id, err := uuid.Parse(rawID)
	if err != nil {
		return "", httpx.BadRequest("资信记录标识无效")
	}
	tag, err := w.tx.Exec(w.ctx,
		"UPDATE credential_items SET data = $4, updated_at = now() WHERE tenant_id = $1 AND kind = $2 AND id = $3",
		w.tenantID, kind, id, data)
	if err == nil && tag.RowsAffected() == 0 {
		return "", httpx.NotFound("资信记录不存在")
	}
	return id.String(), err
}

func (w credentialWrite) createItem(kind string, data []byte) (store.CredentialItem, error) {
	next, err := w.q.NextCredentialSortOrder(w.ctx, store.NextCredentialSortOrderParams{TenantID: w.tenantID, Kind: kind})
	if err != nil {
		return store.CredentialItem{}, err
	}
	return w.q.CreateCredentialItem(w.ctx, store.CreateCredentialItemParams{TenantID: w.tenantID, Kind: kind, Data: data, SortOrder: next})
}

func (c *Credential) AddProfileImages(e echo.Context) error {
	var req struct {
		FieldKey  string   `json:"fieldKey"`
		FilePaths []string `json:"filePaths"`
	}
	if err := e.Bind(&req); err != nil || len(req.FilePaths) == 0 {
		return httpx.BadRequest("缺少要上传的图片")
	}
	input := make([]credentialNewImage, 0, len(req.FilePaths))
	for _, filePath := range req.FilePaths {
		input = append(input, credentialNewImage{FieldKey: req.FieldKey, FilePath: filePath})
	}
	images, err := c.prepareImages(requestUploadOwner(e), "profile", input)
	if err != nil {
		return err
	}
	snapshot, err := c.mutate(e, func(write credentialWrite) error {
		return write.saveImages("profile", "1", images)
	})
	return credentialResponse(e, snapshot, err, false)
}

var credentialFields = map[string]string{
	"profile":     "officeEnvironment businessLicense legalRepresentativeIdEmblem legalRepresentativeIdPortrait legalRepresentativeAuthorization authorizedRepresentativeIdEmblem authorizedRepresentativeIdPortrait basicDepositAccountInfo creditChinaReport governmentProcurementRecord enterpriseCreditReport dishonestEnforcementQuery taxCertificate auditReport socialSecurityCertificate bankAccountLicense",
	"certificate": "certificateImages",
	"employee":    "employeeSocialSecurity employeeIdEmblem employeeIdPortrait laborContract educationCertificate driverLicense skillCertificate",
	"project":     "projectContract bidWinningNotice projectAcceptanceCertificate paymentInvoice",
	"other":       "otherMaterialImages",
}

type credentialUpload struct {
	credentialNewImage
	filePath string
	name     string
	mime     string
	size     int64
}

func (c *Credential) prepareImages(owner upload.Owner, ownerType string, input []credentialNewImage) ([]credentialUpload, error) {
	images := make([]credentialUpload, 0, len(input))
	fields := strings.Fields(credentialFields[ownerType])
	for _, image := range input {
		if !slices.Contains(fields, image.FieldKey) {
			return nil, httpx.BadRequest("资信图片栏目无效")
		}
		source, err := c.resolveImageUpload(owner, image.FilePath)
		if err != nil {
			return nil, err
		}
		image.CustomName = strings.TrimSpace(image.CustomName)
		source.credentialNewImage = image
		images = append(images, source)
	}
	return images, nil
}

func (c *Credential) resolveImageUpload(owner upload.Owner, uploadPath string) (credentialUpload, error) {
	filePath, err := c.uploads.Resolve(owner, uploadPath)
	if err != nil {
		return credentialUpload{}, httpx.BadRequest(err.Error())
	}
	file, err := os.Open(filePath)
	if err != nil {
		return credentialUpload{}, httpx.BadRequest("无法读取上传的图片")
	}
	defer file.Close()
	info, statErr := file.Stat()
	var header [512]byte
	length, readErr := io.ReadFull(file, header[:])
	if statErr != nil || (readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF)) {
		return credentialUpload{}, httpx.BadRequest("无法读取上传的图片")
	}
	mime := http.DetectContentType(header[:length])
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/bmp", "image/gif":
		return credentialUpload{filePath: filePath, name: filepath.Base(filePath), mime: mime, size: info.Size()}, nil
	default:
		return credentialUpload{}, httpx.BadRequest("仅支持 PNG、JPG、WebP、BMP 和 GIF 图片")
	}
}

func (w credentialWrite) saveImages(ownerType, ownerID string, images []credentialUpload) error {
	for _, image := range images {
		file, err := os.Open(image.filePath)
		if err != nil {
			return err
		}
		name := image.name
		asset, err := w.assets.Put(w.ctx, artifact.PutRequest{
			Scope:    storage.Scope{TenantID: w.owner.TenantID},
			OwnerID:  w.owner.UserID,
			Name:     path.Join("credential", uuid.NewString(), name),
			Kind:     artifact.KindCredential,
			MimeType: image.mime,
			Size:     image.size,
			Content:  file,
		})
		file.Close()
		if err != nil {
			return err
		}
		data, err := json.Marshal(map[string]string{
			"ownerType": ownerType, "ownerId": ownerID, "fieldKey": image.FieldKey,
			"originalName": name, "customName": image.CustomName, "assetId": asset.ID,
		})
		if err != nil {
			return err
		}
		if _, err := w.createItem("image", data); err != nil {
			return err
		}
	}
	return nil
}

func (w credentialWrite) deleteImage(imageID, ownerType, ownerID string) error {
	id, err := uuid.Parse(imageID)
	if err != nil {
		return httpx.BadRequest("资信图片标识无效")
	}
	var assetID *string
	err = w.tx.QueryRow(w.ctx, `
		DELETE FROM credential_items
		WHERE tenant_id = $1 AND kind = 'image' AND id = $2
		  AND ($3 = '' OR (data->>'ownerType' = $3 AND data->>'ownerId' = $4))
		RETURNING data->>'assetId'
	`, w.tenantID, id, ownerType, ownerID).Scan(&assetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || assetID == nil {
		return err
	}
	return w.assets.Delete(w.ctx, w.owner.TenantID, *assetID)
}

func (w credentialWrite) renameImage(imageID, ownerType, ownerID, name string) error {
	id, err := uuid.Parse(imageID)
	if err != nil {
		return httpx.BadRequest("资信图片标识无效")
	}
	_, err = w.tx.Exec(w.ctx, `
		UPDATE credential_items
		SET data = jsonb_set(data, '{customName}', to_jsonb($5::text)), updated_at = now()
		WHERE tenant_id = $1 AND kind = 'image' AND id = $2
		  AND data->>'ownerType' = $3 AND data->>'ownerId' = $4
	`, w.tenantID, id, ownerType, ownerID, strings.TrimSpace(name))
	return err
}

func (c *Credential) deleteHandler(kind credentialKind) echo.HandlerFunc {
	return func(e echo.Context) error {
		var request map[string]string
		if err := e.Bind(&request); err != nil {
			return httpx.BadRequest("请求体格式错误")
		}
		itemID := request[kind.idField]
		if itemID == "" {
			itemID = request["id"]
		}
		id, err := uuid.Parse(itemID)
		if err != nil {
			return httpx.BadRequest("资信记录标识无效")
		}
		snapshot, err := c.mutate(e, func(write credentialWrite) error {
			if kind.kind == credentialImageKind.kind {
				return write.deleteImage(id.String(), "", "")
			}
			rows, err := write.tx.Query(write.ctx, `
				DELETE FROM credential_items
				WHERE tenant_id = $1 AND kind = 'image'
				  AND data->>'ownerType' = $2 AND data->>'ownerId' = $3
				RETURNING data->>'assetId'
			`, write.tenantID, kind.owner, id.String())
			if err != nil {
				return err
			}
			assetIDs, err := pgx.CollectRows(rows, pgx.RowTo[*string])
			if err != nil {
				return err
			}
			for _, assetID := range assetIDs {
				if assetID != nil {
					if err := write.assets.Delete(write.ctx, write.owner.TenantID, *assetID); err != nil {
						return err
					}
				}
			}
			_, err = write.tx.Exec(write.ctx,
				"DELETE FROM credential_items WHERE tenant_id = $1 AND kind = $2 AND id = $3",
				write.tenantID, kind.kind, id)
			return err
		})
		return credentialResponse(e, snapshot, err, true)
	}
}

func credentialResponse(e echo.Context, snapshot *credentialSnapshot, err error, wrapped bool) error {
	if err != nil {
		return err
	}
	if wrapped {
		return httpx.OK(e, map[string]any{"snapshot": snapshot, "fileDeleteFailures": []string{}})
	}
	return httpx.OK(e, snapshot)
}
