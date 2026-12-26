package main

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/server/internal/catalog"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

func loadPublishedMod(ctx *gin.Context, cat *catalog.Service, modID string) (*model.ModDetails, bool) {
	details, err := cat.GetModDetails(modID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			ctx.JSON(http.StatusNotFound, gin.H{"error": "Mod not found"})
			return nil, false
		}
		slog.ErrorContext(ctx, "Failed to get mod details", "mod_id", modID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod details"})
		return nil, false
	}
	if details.Status != "" && details.Status != model.StatusPublished {
		ctx.JSON(http.StatusNotFound, gin.H{"error": "Mod not found"})
		return nil, false
	}
	return details, true
}

func mountCatalogRoutes(api *gin.RouterGroup, cat *catalog.Service) {
	api.GET(rest.EndpointGetModList.Route, func(ctx *gin.Context) {
		after := ctx.Query("after")
		limitStr := ctx.Query("limit")
		limit := 0
		if limitStr != "" {
			var err error
			limit, err = strconv.Atoi(limitStr)
			if err != nil {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": "Invalid limit parameter"})
				return
			}
		}

		modIDs, nextID, err := cat.GetModIds(after, limit)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod IDs", "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod IDs"})
			return
		}

		ctx.JSON(http.StatusOK, restmodel.ModListResult{
			IDs:    modIDs,
			NextID: nextID,
		})
	})
	api.GET(rest.EndpointGetModDetail.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		details, ok := loadPublishedMod(ctx, cat, modID)
		if !ok {
			return
		}
		ctx.JSON(http.StatusOK, details)
	})
	api.GET(rest.EndpointGetModVersionList.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		if _, ok := loadPublishedMod(ctx, cat, modID); !ok {
			return
		}

		versionIDs, err := cat.GetModVersionIds(modID)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to get mod version IDs", "mod_id", modID, "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod version IDs"})
			return
		}

		ctx.JSON(http.StatusOK, restmodel.ModVersionListResult{
			IDs: versionIDs,
		})
	})
	api.GET(rest.EndpointGetModVersionDetail.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		versionID := ctx.Param("version_id")
		if _, ok := loadPublishedMod(ctx, cat, modID); !ok {
			return
		}

		details, err := cat.GetModVersionDetails(modID, versionID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				ctx.JSON(http.StatusNotFound, gin.H{"error": "Mod version not found"})
				return
			}
			slog.ErrorContext(ctx, "Failed to get mod version details", "mod_id", modID, "version_id", versionID, "error", err)
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get mod version details"})
			return
		}

		ctx.JSON(http.StatusOK, details)
	})
	api.GET(rest.EndpointGetModThumbnail.Route, func(ctx *gin.Context) {
		modID := ctx.Param("mod_id")
		modDetails, ok := loadPublishedMod(ctx, cat, modID)
		if !ok {
			return
		}

		thumbnailURI := modDetails.ThumbnailURI

		if thumbnailURI == nil {
			ctx.JSON(http.StatusNotFound, gin.H{"error": "Thumbnail not found"})
			return
		}

		ctx.Redirect(http.StatusFound, *thumbnailURI)
	})
}
