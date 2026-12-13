// Package middleware 提供 HTTP 中间件。
package middleware

import (
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/auth"
	"milobid-web/internal/http/httpx"
)

// Context key。用 string 常量而非自定义类型，
// 是为了能在 echo 的 map 里直接读写，同时集中定义避免拼写错误。
const (
	CtxUserID   = "auth.user_id"
	CtxTenantID = "auth.tenant_id"
	CtxRole     = "auth.role"
	CtxProject  = "req.project_id"
	CtxDocument = "req.document_id"
)

// Auth 校验 Bearer 令牌并把身份写入 context。
//
// 关键：tenant_id 只从令牌里取，绝不从请求头/请求体取。
// 这是租户隔离的第一道闸——即使前端传了别的 tenant_id 也不认。
//
// demo 非空时开启演示旁路：无令牌或令牌无效时，注入默认单用户身份，
// 不删除登录/租户逻辑，关掉 DEMO_AUTH_BYPASS 即恢复强制登录。
func Auth(mgr *auth.Manager, demo *auth.DemoIdentity) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			raw := bearerToken(c)
			if raw == "" {
				if demo != nil {
					return applyIdentity(c, next, demo.UserID, demo.TenantID, demo.Role)
				}
				return httpx.Unauthorized("缺少访问令牌")
			}

			claims, err := mgr.ParseAccessToken(raw)
			if err != nil {
				if demo != nil {
					return applyIdentity(c, next, demo.UserID, demo.TenantID, demo.Role)
				}
				return err
			}

			return applyIdentity(c, next, claims.UserID, claims.TenantID, claims.Role)
		}
	}
}

func applyIdentity(c echo.Context, next echo.HandlerFunc, userID, tenantID, role string) error {
	c.Set(CtxUserID, userID)
	c.Set(CtxTenantID, tenantID)
	c.Set(CtxRole, role)

	ctx := auth.WithIdentity(c.Request().Context(), userID, tenantID, role)
	c.SetRequest(c.Request().WithContext(ctx))
	return next(c)
}

// RequireRole 限制角色。必须在 Auth 之后使用。
func RequireRole(roles ...string) echo.MiddlewareFunc {
	allowed := make(map[string]struct{}, len(roles))
	for _, r := range roles {
		allowed[r] = struct{}{}
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			role, _ := c.Get(CtxRole).(string)
			if _, ok := allowed[role]; !ok {
				return httpx.Forbidden("需要更高权限")
			}
			return next(c)
		}
	}
}

// IsAdministrator reports whether the role can manage the workbench.
func IsAdministrator(role string) bool {
	return role == "owner" || role == "admin"
}

// RequireAdministrator restricts a route to administrators after Auth.
func RequireAdministrator(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		role, _ := c.Get(CtxRole).(string)
		if !IsAdministrator(role) {
			return httpx.Forbidden("需要管理员权限")
		}
		return next(c)
	}
}

// ProjectScope 从 X-Project-Id 或路径参数读取项目 ID，写入 context。
//
// WorkspaceScope 在路由执行业务逻辑前校验归属。
func ProjectScope() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			pid := c.Request().Header.Get("X-Project-Id")
			if pid == "" {
				pid = c.Param("projectId")
			}
			if pid != "" {
				c.Set(CtxProject, pid)
				ctx := auth.WithProject(c.Request().Context(), pid)
				c.SetRequest(c.Request().WithContext(ctx))
			}
			did := c.Request().Header.Get("X-Document-Id")
			if did == "" {
				did = c.Param("documentId")
			}
			if did != "" {
				c.Set(CtxDocument, did)
				ctx := auth.WithDocument(c.Request().Context(), did)
				c.SetRequest(c.Request().WithContext(ctx))
			}
			return next(c)
		}
	}
}

// bearerToken 从 Authorization 头提取 Bearer 令牌。
func bearerToken(c echo.Context) string {
	h := c.Request().Header.Get("Authorization")
	if h == "" {
		// 兼容 SSE：EventSource 不能设置请求头，退化为 query 参数
		return c.QueryParam("access_token")
	}
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return h[len(prefix):]
	}
	return ""
}

// WorkspaceScope rejects stale identities after reassignment, including still-valid signed tokens.
// Check the selected project and document in the same round trip as membership.
func WorkspaceScope(pool *pgxpool.Pool) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ctx := c.Request().Context()
			id := auth.IdentityFrom(ctx)
			project, document := auth.ProjectFrom(ctx), auth.DocumentFrom(ctx)
			if (project != "" && uuid.Validate(project) != nil) || (document != "" && (project == "" || uuid.Validate(document) != nil)) {
				return httpx.NotFound("项目或文稿不存在")
			}
			var active, allowed bool
			err := pool.QueryRow(ctx, `SELECT EXISTS (
     SELECT 1 FROM users u JOIN tenants t ON u.tenant_id=t.id
     WHERE u.id=$1 AND t.id=$2 AND u.role=$3 AND u.status='active' AND t.status='active'
   ), ($4::uuid IS NULL OR EXISTS (
     SELECT 1 FROM projects p WHERE p.tenant_id=$2 AND p.id=$4 AND p.deleted_at IS NULL
       AND ($5::uuid IS NULL OR EXISTS (
         SELECT 1 FROM bid_documents d WHERE d.id=$5 AND d.project_id=p.id AND d.tenant_id=p.tenant_id AND d.deleted_at IS NULL
       ))
   ))`, id.UserID, id.TenantID, id.Role, optionalScopeID(project), optionalScopeID(document)).Scan(&active, &allowed)
			if err != nil {
				return httpx.Internal(err)
			}
			if !active {
				return httpx.Unauthorized("工作区已变更，请重新登录")
			}
			if !allowed {
				return httpx.NotFound("项目或文稿不存在")
			}
			return next(c)
		}
	}
}

func optionalScopeID(id string) any {
	if id == "" {
		return nil
	}
	return id
}
