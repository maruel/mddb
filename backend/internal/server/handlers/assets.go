// Handles node asset uploads and parent-session-bound retrieval with current membership checks.

package handlers

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/storage/content"
)

// AssetHandler handles asset/file-related HTTP requests.
type AssetHandler struct {
	Svc *Services
	Cfg *Config
}

// UploadNodeAssetHandler handles asset uploading (multipart/form-data).
// This is a raw [http.HandlerFunc] because it handles multipart forms.
func (h *AssetHandler) UploadNodeAssetHandler(w http.ResponseWriter, r *http.Request) {
	wsIDStr := r.PathValue("wsID")
	nodeIDStr := r.PathValue("id")

	wsID, err := ksid.Parse(wsIDStr)
	if err != nil {
		WriteError(w, r, dto.BadRequest("invalid_ws_id"))
		return
	}
	nodeID, err := ksid.Parse(nodeIDStr)
	if err != nil {
		WriteError(w, r, dto.BadRequest("invalid_node_id"))
		return
	}

	// Body limits govern transport independently of retained asset limits. The
	// storage owner checks growing assets only, so shrinking stays possible.
	maxBytes := h.Cfg.Snapshot().Quotas.MaxRequestBodyBytes
	if maxBytes > 0 {
		if r.ContentLength > maxBytes {
			WriteError(w, r, dto.PayloadTooLarge(maxBytes))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil { //nolint:gosec // G120: MaxBytesReader enforces the configured body limit; zero explicitly permits unlimited requests.
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			WriteError(w, r, dto.PayloadTooLarge(maxBytes))
			return
		}
		WriteError(w, r, dto.BadRequest("form_parse"))
		return
	}
	defer func(ctx context.Context) {
		if err := r.MultipartForm.RemoveAll(); err != nil {
			slog.ErrorContext(ctx, "Failed to remove multipart staging", "err", err)
		}
	}(r.Context())

	file, header, err := r.FormFile("file")
	if err != nil {
		WriteError(w, r, dto.MissingField("file"))
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Error("Failed to close uploaded file", "error", err)
		}
	}()

	// Get user from context (set by WrapAuthRaw middleware)
	user := reqctx.User(r.Context())
	if user == nil {
		slog.ErrorContext(r.Context(), "Asset upload without a user", "rid", r.Header.Get("X-Request-ID"))
		WriteError(w, r, dto.Internal("user_context"))
		return
	}

	author := GitAuthor(user)
	ws, err := h.Svc.FileStore.GetWorkspaceStore(r.Context(), wsID)
	if err != nil {
		slog.ErrorContext(r.Context(), "Failed to open workspace", "err", err, "wsID", wsID, "rid", r.Header.Get("X-Request-ID"))
		WriteError(w, r, dto.Internal("workspace"))
		return
	}

	// Verify node exists before saving asset
	if _, err := ws.ReadNode(r.Context(), nodeID); err != nil {
		WriteError(w, r, dto.NotFound("node"))
		return
	}

	asset, err := ws.SaveAsset(r.Context(), nodeID, header.Filename, file, header.Size, author)
	if err != nil {
		slog.ErrorContext(r.Context(), "Failed to save asset", "err", err, "nodeID", nodeID, "filename", header.Filename, "wsID", wsID, "author", author, "rid", r.Header.Get("X-Request-ID"))
		WriteError(w, r, dto.InternalWithError("asset_save", err))
		return
	}

	h.Svc.PublishAssetEvent(r.Context(), wsID, nodeID, user.ID)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	resp := dto.UploadNodeAssetResponse{
		ID:       asset.ID,
		Name:     asset.Name,
		Size:     asset.Size,
		MimeType: asset.MimeType,
		URL:      h.Cfg.GenerateSignedAssetURL(r.Context(), wsID, nodeID, asset.Name),
	}
	if err := json.MarshalWrite(w, resp); err != nil {
		slog.Error("Failed to write asset response", "error", err)
	}
}

// ServeAssetFile serves the binary data of an asset.
// This is a raw [http.HandlerFunc] for direct file serving.
// The signature binds path, parent session, and expiry. Every read rechecks the
// parent lifecycle and current workspace membership, without authorization caching.
// Revocation applies to reads that start after it: a response whose checks
// passed completes.
func (h *AssetHandler) ServeAssetFile(w http.ResponseWriter, r *http.Request) {
	wsIDStr := r.PathValue("wsID")
	nodeIDStr := r.PathValue("id")
	assetName := r.PathValue("name")

	// Verify signature
	w.Header().Set("Cache-Control", "no-store")
	sidString := r.URL.Query().Get("sid")
	sig := r.URL.Query().Get("sig")
	expStr := r.URL.Query().Get("exp")
	if sig == "" || expStr == "" {
		WriteError(w, r, dto.Forbidden("missing_signature"))
		return
	}

	expiry, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		WriteError(w, r, dto.Forbidden("invalid_expiry"))
		return
	}

	// Check if URL has expired
	if time.Now().Unix() >= expiry {
		WriteError(w, r, dto.Forbidden("expired_url"))
		return
	}

	wsID, err := ksid.Parse(wsIDStr)
	if err != nil {
		WriteError(w, r, dto.BadRequest("invalid_ws_id"))
		return
	}
	nodeID, err := ksid.Parse(nodeIDStr)
	if err != nil {
		WriteError(w, r, dto.BadRequest("invalid_node_id"))
		return
	}

	// Verify signature matches the path and expiry
	path := fmt.Sprintf("%s/%s/%s", wsIDStr, nodeIDStr, assetName)
	if !h.Cfg.VerifyAssetSignature(path, sidString, sig, expiry) {
		WriteError(w, r, dto.Forbidden("invalid_signature"))
		return
	}

	sid, err := ksid.Parse(sidString)
	if err != nil {
		WriteError(w, r, dto.Forbidden("invalid_session"))
		return
	}
	session, err := h.Svc.Session.Get(sid)
	if err != nil || !session.Active(time.Now()) || expiry > session.ExpiresAt.AsTime().Unix() {
		WriteError(w, r, dto.Forbidden("session_expired"))
		return
	}
	user, err := h.Svc.User.Get(session.UserID)
	if err != nil {
		WriteError(w, r, dto.Forbidden("session_user"))
		return
	}
	if _, err := h.Svc.WorkspaceAccess(user, wsID); err != nil {
		WriteError(w, r, dto.Forbidden("workspace_membership"))
		return
	}
	ws, err := h.Svc.FileStore.GetWorkspaceStore(r.Context(), wsID)
	if err != nil {
		slog.ErrorContext(r.Context(), "Failed to open workspace", "err", err, "wsID", wsID, "rid", r.Header.Get("X-Request-ID"))
		WriteError(w, r, dto.Internal("workspace"))
		return
	}
	f, info, err := ws.OpenAsset(nodeID, assetName)
	if err != nil {
		WriteError(w, r, dto.NotFound("asset"))
		return
	}
	defer func(ctx context.Context) {
		if err := f.Close(); err != nil {
			slog.ErrorContext(ctx, "Failed to close asset", "err", err, "asset", assetName)
		}
	}(r.Context())

	mimeType := content.AssetMIMEType(assetName)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	// The policy of the pages allows scripts and style sheets of this origin. Any
	// editor can upload one, so send it as text, which nosniff keeps a browser from
	// loading as anything else.
	if slices.ContainsFunc([]string{"javascript", "ecmascript", "jscript", "livescript", "text/css"}, func(t string) bool {
		return strings.Contains(strings.ToLower(mimeType), t)
	}) {
		mimeType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", mimeType)
	// Any editor can upload HTML or SVG, and this is the origin of the application:
	// a script in the file would act as the visitor. The sandbox runs no script and
	// submits no form. It keeps the origin, because the browser's own player loads
	// a video or a sound with a second request, which an opaque origin blocks.
	w.Header().Set("Content-Security-Policy", "sandbox allow-same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, assetName, info.ModTime(), f)
}
