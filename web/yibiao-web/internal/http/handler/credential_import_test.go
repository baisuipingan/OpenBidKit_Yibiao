package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/config"
	"github.com/patrick/yibiao-web/internal/db"
	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/secret"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
)

func TestCredentialFixtureParsing(t *testing.T) {
	resolve := func(name string) (credentialUpload, error) {
		return credentialUpload{name: name}, nil
	}
	for _, item := range []struct{ manifest, message string }{
		{`{"Projects":[]}`, "存在未知根字段"},
		{`{"profile":{"watermarkEnabled":"true"}}`, "必须是 true 或 false"},
		{`{"certificates":[{"validityMode":"unknown"}]}`, "validityMode 无效"},
		{`{"employees":[{"idValidityMode":"unknown"}]}`, "idValidityMode 无效"},
		{`{"projects":[{"projectType":"unknown"}]}`, "projectType 无效"},
		{`{"otherMaterials":null}`, "必须是数组"},
		{`{"otherMaterials":[null]}`, "必须是对象"},
		{`{"profile":{"companies":"typo"}}`, "包含未知字段"},
		{`{"profile":{"images":{"driverLicense":[]}}}`, "未知图片栏目"},
		{`{"profile":{"images":{"businessLicense":["../image.png"]}}}`, "文件夹内的相对路径"},
		{`{"profile":{"images":{"businessLicense":["C:/image.png"]}}}`, "文件夹内的相对路径"},
		{`{"profile":{"images":{"businessLicense":["./C:/image.png"]}}}`, "文件夹内的相对路径"},
		{`{"profile":{"images":{"businessLicense":["pictures/../device:name/image.png"]}}}`, "文件夹内的相对路径"},
		{`{"profile":{"images":{"businessLicense":["pictures/\u0085image.png"]}}}`, "文件夹内的相对路径"},
		{`{"profile":{"images":{"businessLicense":["nested/image.svg"]}}}`, "不是支持的图片格式"},
		{`{} {}`, "根对象后存在其他内容"},
	} {
		if _, err := parseCredentialFixture([]byte(item.manifest), resolve); err == nil || !strings.Contains(err.Error(), item.message) {
			t.Errorf("%s should fail with %s, got %v", item.manifest, item.message, err)
		}
	}
	fixture, err := parseCredentialFixture([]byte("\ufeff"+`{"profile":{"images":{"businessLicense":["x/../images/证照.png",{"path":".\\images\\证照.png","customName":"执照"}]}}}`), resolve)
	if err != nil {
		t.Fatal(err)
	}
	if images := fixture.Profile.Images; len(images) != 2 || images[0].name != "images/证照.png" || images[1].name != images[0].name || images[1].CustomName != "执照" {
		t.Fatalf("unexpected image paths: %+v", images)
	}
}

func TestCredentialFixtureReplacement(t *testing.T) {
	dsn := os.Getenv("YIBIAO_CREDENTIAL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set YIBIAO_CREDENTIAL_TEST_DATABASE_URL to an isolated PostgreSQL database")
	}
	ctx := t.Context()
	if err := db.Migrate(ctx, config.DBConfig{URL: dsn}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend, err := storage.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	assets := artifact.NewService(pool, backend, log)
	uploads, err := upload.NewService(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	settingsSvc := settings.NewService(pool, secret.PlainCipher{}, "", log)
	owner := upload.Owner{TenantID: uuid.NewString(), UserID: uuid.NewString()}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id,slug,name) VALUES ($1,$2,'资信库夹具')`, owner.TenantID, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DELETE FROM tenants WHERE id=$1", owner.TenantID)
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,tenant_id,email,password_hash) VALUES ($1,$2,'fixture@example.test','fixture')`, owner.UserID, owner.TenantID); err != nil {
		t.Fatal(err)
	}
	h := NewCredential(pool, uploads, assets, settingsSvc)
	server := echo.New()
	server.HTTPErrorHandler = httpx.ErrorHandler
	server.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(middleware.CtxTenantID, owner.TenantID)
			c.Set(middleware.CtxUserID, owner.UserID)
			c.Set(middleware.CtxRole, "owner")
			return next(c)
		}
	})
	h.Register(server.Group("/api"))
	send := func(route string, body any, status int, dst any) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/credential-library/"+route, bytes.NewReader(data))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		res := httptest.NewRecorder()
		server.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s returned %d: %s", route, res.Code, res.Body)
		}
		if dst == nil {
			return
		}
		var envelope struct{ Data json.RawMessage }
		if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(envelope.Data, dst); err != nil {
			t.Fatal(err)
		}
	}
	push := func(user upload.Owner, name string, raw []byte) string {
		t.Helper()
		id, pseudo, err := uploads.NewPending(user, "", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := uploads.Save(ctx, user, id, name, "", bytes.NewReader(raw), 1<<20); err != nil {
			t.Fatal(err)
		}
		return pseudo
	}
	makePNG := func(col color.RGBA) []byte {
		t.Helper()
		picture := image.NewRGBA(image.Rect(0, 0, 3, 3))
		picture.SetRGBA(0, 0, col)
		var data bytes.Buffer
		if err := png.Encode(&data, picture); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	objectCount := func() int {
		t.Helper()
		count := 0
		if err := filepath.WalkDir(backend.Root(), func(_ string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				count++
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return count
	}
	readImage := func(id string, expected []byte) {
		t.Helper()
		reader, entry, err := assets.GetByID(ctx, owner.TenantID, id)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		raw, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(raw, expected) || entry.MimeType != "image/png" {
			t.Fatalf("credential original differs for %s: %v", id, err)
		}
	}
	const importRoute = "import-test-data"
	oldPNG := makePNG(color.RGBA{R: 200, A: 255})
	oldImage := push(owner, "旧执照.png", oldPNG)
	send("save-profile", map[string]any{"companyName": "原企业", "fax": "原传真"}, http.StatusOK, nil)
	send("add-profile-images", map[string]any{"fieldKey": "businessLicense", "filePaths": []string{oldImage}}, http.StatusOK, nil)
	send("save-employee", map[string]any{"record": map[string]string{"name": "原员工"}}, http.StatusOK, nil)
	var before credentialSnapshot
	send("load", nil, http.StatusOK, &before)
	oldAssetID := before.Images[0]["assetId"].(string)

	newPNG := makePNG(color.RGBA{G: 200, A: 255})
	newImage := push(owner, "新《执照》.png", newPNG)
	manifest := push(owner, credentialFixtureName, []byte(`{
		"profile":{"companyName":"测试企业","registeredCapital":3000,"watermarkEnabled":true,"images":{"businessLicense":[{"path":".\\证照\\新《执照》.png","customName":"  新版营业执照  "},"证照/旧执照.png"]}},
		"certificates":[{"name":"安全资质","validityMode":"long-term","validTo":"2030-01-01","images":{"certificateImages":["证照/新《执照》.png"]}}],
		"employees":[{"name":"测试员工","idValidityMode":"range","idValidTo":"2035-01-01","images":{"employeeIdEmblem":["证照/新《执照》.png"]}}],
		"projects":[{"projectName":"测试业绩","projectType":"construction","images":{"projectContract":["证照/新《执照》.png"]}}],
		"otherMaterials":[{"name":"测试资料","images":{"otherMaterialImages":["证照/新《执照》.png"]}}]
	}`))
	request := credentialImportRequest{Manifest: manifest, Files: map[string]string{"证照/新《执照》.png": newImage, "证照/旧执照.png": oldImage}}
	send(importRoute, request, http.StatusForbidden, nil)
	if err := settingsSvc.SaveDeveloperMode(ctx, owner.TenantID, true); err != nil {
		t.Fatal(err)
	}
	assertUnchanged := func() {
		t.Helper()
		var saved credentialSnapshot
		send("load", nil, http.StatusOK, &saved)
		if !reflect.DeepEqual(saved, before) || objectCount() != 1 {
			t.Fatalf("failed import replaced rows or left new objects: %+v", saved)
		}
		readImage(oldAssetID, oldPNG)
	}
	send(importRoute, credentialImportRequest{Manifest: manifest, Files: map[string]string{"证照/新《执照》.png": newImage}}, http.StatusBadRequest, nil)
	assertUnchanged()
	foreignImage := push(upload.Owner{TenantID: owner.TenantID, UserID: uuid.NewString()}, "已上传.png", newPNG)
	send(importRoute, credentialImportRequest{Manifest: manifest, Files: map[string]string{"证照/新《执照》.png": foreignImage, "证照/旧执照.png": oldImage}}, http.StatusBadRequest, nil)
	assertUnchanged()
	rollbackManifest := push(owner, credentialFixtureName, []byte(`{"profile":{"images":{"businessLicense":["新.png"]}},"otherMaterials":[{"name":"强制出错\u0000"}]}`))
	send(importRoute, credentialImportRequest{Manifest: rollbackManifest, Files: map[string]string{"新.png": newImage}}, http.StatusInternalServerError, nil)
	assertUnchanged()

	var result struct {
		Snapshot           credentialSnapshot
		Counts             map[string]int
		FileDeleteFailures []string
	}
	send(importRoute, request, http.StatusOK, &result)
	wantCounts := map[string]int{"certificates": 1, "employees": 1, "projects": 1, "otherMaterials": 1, "images": 6}
	if !reflect.DeepEqual(result.Counts, wantCounts) || len(result.FileDeleteFailures) != 0 {
		t.Fatalf("wrong import counts: %+v", result)
	}
	saved := result.Snapshot
	if saved.Profile["companyName"] != "测试企业" || saved.Profile["registeredCapital"] != "3000" || saved.Profile["fax"] != nil || saved.Profile["watermarkEnabled"] != true || saved.Certificates[0]["validTo"] != "" || saved.Employees[0]["idValidTo"] != "2035-01-01" || saved.Employees[0]["employeeId"] == before.Employees[0]["employeeId"] {
		t.Fatalf("saved records should fully replace the previous library: %+v", saved)
	}
	ownerIDs := map[string]any{"profile": "1", "certificate": saved.Certificates[0]["certificateId"], "employee": saved.Employees[0]["employeeId"], "project": saved.Projects[0]["projectId"], "other": saved.OtherMaterials[0]["materialId"]}
	for index, picture := range saved.Images {
		if picture["ownerId"] != ownerIDs[picture["ownerType"].(string)] || int(picture["sortOrder"].(float64)) != index {
			t.Fatalf("wrong image owner or order: %+v", picture)
		}
		if index == 0 && (picture["customName"] != "  新版营业执照  " || picture["originalName"] != "新《执照》.png") {
			t.Fatalf("wrong image metadata: %+v", picture)
		}
		expected := newPNG
		if index == 1 {
			expected = oldPNG
		}
		readImage(picture["assetId"].(string), expected)
	}
	if _, _, err := assets.GetByID(ctx, owner.TenantID, oldAssetID); !errors.Is(err, artifact.ErrAssetNotFound) {
		t.Fatalf("old credential image index still accessible: %v", err)
	}
	var reloaded credentialSnapshot
	send("load", nil, http.StatusOK, &reloaded)
	if !reflect.DeepEqual(reloaded, saved) {
		t.Fatalf("loaded snapshot differs from committed import: %+v", reloaded)
	}
}
