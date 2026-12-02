package handler

import (
	"net/http"

	"github.com/phongnd2802/trelis/internal/types"
)

// VersionHandler answers requests about the build this service runs.
type VersionHandler struct {
	info types.VersionInfo
}

// NewVersionHandler creates a new version handler that answers with info.
func NewVersionHandler(info types.VersionInfo) *VersionHandler {
	return &VersionHandler{info: info}
}

// Version answers GET /version with the build revision, the Prompt Set
// Version, every Prompt Version, the model behind each configured role, the
// tokenizer Chunk sizes are counted with and the effective chunking
// configuration, in the usual response envelope. It never carries a base URL,
// key or price.
//
//	@Summary		Get the build version
//	@Description	Returns the git revision this binary was built from, the Prompt Set Version, every Prompt Version, the model behind each configured role, the tokenizer Chunk sizes are counted with and the effective chunking configuration. It never carries a base URL, API key or price.
//	@Tags			system
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	handler.DataResponse{data=types.VersionInfo}
//	@Failure		401	{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		500	{object}	router.ErrorResponse	"The API key could not be checked"
//	@Router			/version [get]
func (h *VersionHandler) Version(w http.ResponseWriter, r *http.Request) {
	writeData(r.Context(), w, http.StatusOK, h.info)
}
