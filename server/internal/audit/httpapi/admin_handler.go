package httpapi

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/platform/httputil"
)

// RegisterAdminRoutes mounts GET /audit-logs on admin (caller must apply authhttp.RequireScope("audit:read")).
func RegisterAdminRoutes(admin *gin.RouterGroup, store audit.Store) {
	admin.GET("/audit-logs", func(ctx *gin.Context) {
		limit := 50
		if raw := strings.TrimSpace(ctx.Query("limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 200 {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "limit must be between 1 and 200")
				return
			}
			limit = parsed
		}
		var before *time.Time
		if raw := strings.TrimSpace(ctx.Query("before")); raw != "" {
			parsed, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "before must be RFC3339 timestamp")
				return
			}
			before = &parsed
		}
		beforeID := strings.TrimSpace(ctx.Query("before_id"))
		if beforeID != "" {
			if before == nil {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "before is required when before_id is specified")
				return
			}
			if _, err := uuid.Parse(beforeID); err != nil {
				httputil.WriteError(ctx, http.StatusBadRequest, rest.ErrorCodeInvalidRequest, "before_id must be a valid UUID")
				return
			}
		}
		entries, err := store.List(ctx.Request.Context(), audit.ListFilter{
			Action:     strings.TrimSpace(ctx.Query("action")),
			TargetType: strings.TrimSpace(ctx.Query("target_type")),
			Before:     before,
			BeforeID:   beforeID,
			Limit:      limit,
		})
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "Failed to list audit logs", "error", err)
			httputil.WriteError(ctx, http.StatusInternalServerError, "", "failed to list audit logs")
			return
		}
		out := make([]rest.AdminAuditEntry, len(entries))
		for i, e := range entries {
			out[i] = rest.AdminAuditEntry{
				ID:             e.ID,
				ActorAccountID: e.ActorAccountID,
				ActorType:      e.ActorType,
				Action:         e.Action,
				TargetType:     e.TargetType,
				TargetID:       e.TargetID,
				Diff:           e.Diff,
				IPHash:         e.IPHash,
				CreatedAt:      e.CreatedAt,
			}
		}
		ctx.JSON(http.StatusOK, rest.AdminAuditLogsResponse{Entries: out})
	})
}
