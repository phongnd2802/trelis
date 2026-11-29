package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ToolApprovalHandler processes HTTP requests about Tool Approvals: the
// Principal's yes or no to one External Tool call of a streamed Agent Answer.
type ToolApprovalHandler struct {
	service interfaces.ToolApprovalService
}

// NewToolApprovalHandler creates a new Tool Approval handler.
func NewToolApprovalHandler(service interfaces.ToolApprovalService) *ToolApprovalHandler {
	return &ToolApprovalHandler{service: service}
}

// Resolve answers POST /tool-approvals/{id}: the asking Principal approves or
// rejects one pending External Tool call. Approving with remember also allows
// the tool for the rest of the Conversation, which needs the approval to
// belong to one. The answered approval is returned as GET returns it. An
// unknown, foreign or malformed id is the same 404 body; an approval that is
// no longer pending or has expired is a 409.
//
//	@Summary		Resolve a Tool Approval
//	@Description	Approves or rejects one pending External Tool call of a streamed Agent Answer, as the Principal the call asked. decision is "approve" or "reject"; remember is valid only with approve and also allows the tool for the rest of the Conversation, which requires the approval to belong to one. The waiting answer continues after the decision commits: an approved call runs; a rejected call does not run and the model reads "the asking Principal rejected this External Tool call". The answered approval is returned exactly as GET /tool-approvals/{id} returns it. Only the Principal who was asked can resolve it; any other caller, an unknown id and a malformed id all answer the same 404 body, and an approval that is no longer pending or has expired answers 409.
//	@Tags			answering
//	@Accept			json
//	@Produce		json
//	@Security		bearerAuth
//	@Param			id		path	string							true	"Tool Approval ID"	format(uuid)
//	@Param			request	body	types.ToolApprovalResolution	true	"The decision and whether it also allows the tool for the rest of the Conversation"
//	@Success		200		{object}	handler.DataResponse{data=types.ToolApproval}	"The resolved Tool Approval"
//	@Failure		400		{object}	handler.ErrorResponse	"A body that is not one JSON object, an unknown field, a decision other than approve or reject, remember with reject, or remember without a Conversation"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{object}	handler.ErrorResponse	"No Tool Approval with that id was asked of the caller; a malformed id answers the same body"
//	@Failure		409		{object}	handler.ErrorResponse	"The Tool Approval is no longer pending or has expired"
//	@Failure		413		{object}	handler.ErrorResponse	"Request body larger than 64 KiB"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/tool-approvals/{id} [post]
func (h *ToolApprovalHandler) Resolve(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, jsonBodyLimit)
	resolution, appErr := decodeJSONRequest[types.ToolApprovalResolution](r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	approval, err := h.service.Resolve(r.Context(), approvalID(r), *resolution)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, approval)
}

// Get answers GET /tool-approvals/{id} with the caller's stored Tool
// Approval. Together with the answer's replayed SSE events, this is how a
// pending approval survives a reconnect. Another Principal's approval and a
// malformed id answer the same 404 body.
//
//	@Summary		Read a Tool Approval
//	@Description	Returns one Tool Approval of the caller: id, answer_id, conversation_id (null when the answer had no Conversation), call_id, tool, arguments, status (pending, approved, rejected or expired), remember, created_at, expires_at and resolved_at (null until settled). A pending approval is read here after a reconnect; the answer's Server-Sent Events replay tool_approval too. Only the Principal who was asked can read it; any other caller gets the same 404 body as an unknown or malformed id.
//	@Tags			answering
//	@Produce		json
//	@Security		bearerAuth
//	@Param			id	path		string	true	"Tool Approval ID"	format(uuid)
//	@Success		200	{object}	handler.DataResponse{data=types.ToolApproval}
//	@Failure		401	{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404	{object}	handler.ErrorResponse	"No Tool Approval with that id was asked of the caller; a malformed id answers the same body"
//	@Failure		500	{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/tool-approvals/{id} [get]
func (h *ToolApprovalHandler) Get(w http.ResponseWriter, r *http.Request) {
	approval, err := h.service.Get(r.Context(), approvalID(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, approval)
}

// approvalID parses the route's id. An id that is not a UUID names no Tool
// Approval, so the zero UUID reaches the service's one not-found error and a
// malformed, unknown and foreign id answer the same body.
func approvalID(r *http.Request) uuid.UUID {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return uuid.Nil
	}
	return id
}
