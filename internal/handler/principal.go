package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// PrincipalHandler answers requests about the calling Principal and, for an
// operator, Group membership.
type PrincipalHandler struct {
	service interfaces.PrincipalService
}

// NewPrincipalHandler creates a new Principal handler.
func NewPrincipalHandler(service interfaces.PrincipalService) *PrincipalHandler {
	return &PrincipalHandler{service: service}
}

// Me answers GET /me with the calling Principal, their Groups and whether
// they are an operator, as the bare Principal rather than the response
// envelope (its shape predates the envelope and clients read it as is).
//
//	@Summary		Get the calling Principal
//	@Description	Returns the Principal the API key belongs to, with its Groups and its operator flag, as the bare Principal rather than the response envelope.
//	@Tags			principals
//	@Produce		json
//	@Security		bearerAuth
//	@Success		200	{object}	types.Principal
//	@Failure		401	{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		500	{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/me [get]
func (h *PrincipalHandler) Me(w http.ResponseWriter, r *http.Request) {
	p, err := h.service.GetCurrentPrincipal(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(r.Context(), w, http.StatusOK, p)
}

// GroupMemberRequest is the body of POST /groups/{name}/members.
type GroupMemberRequest struct {
	Principal string `json:"principal"`
}

// AddGroupMember answers POST /groups/{name}/members: only an operator may
// add a Principal to a Group. Adding an existing member again is a no-op.
//
//	@Summary		Add a Group member
//	@Description	Adds the named Principal to the named Group. Only an operator may change Group membership: any other caller gets 403 before the body is read or either name is looked up. For an operator, an unknown Group or Principal is a 404 naming which one. Adding an existing member again is a no-op, and the route answers 204.
//	@Tags			groups
//	@Accept			json
//	@Security		bearerAuth
//	@Param			name	path		string						true	"Group name"
//	@Param			request	body		handler.GroupMemberRequest	true	"The Principal to add"
//	@Success		204		"No Content"
//	@Failure		400		{object}	handler.ErrorResponse	"Malformed body or missing principal"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		403		{object}	handler.ErrorResponse	"The caller is not an operator"
//	@Failure		404		{object}	handler.ErrorResponse	"No Group or Principal with that name; the message names which"
//	@Failure		413		{object}	handler.ErrorResponse	"Request body larger than 64 KiB"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/groups/{name}/members [post]
func (h *PrincipalHandler) AddGroupMember(w http.ResponseWriter, r *http.Request) {
	// The operator check runs before the body is read, so a non-operator
	// gets 403 rather than a parse error or an oversized-body error.
	if err := h.service.EnsureOperator(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, jsonBodyLimit)
	req, appErr := decodeJSONRequest[GroupMemberRequest](r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if req.Principal == "" {
		writeError(w, r, errors.NewBadRequestError("Invalid Group member").WithDetails("principal is required"))
		return
	}
	if err := h.service.AddGroupMember(r.Context(), chi.URLParam(r, "name"), req.Principal); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RemoveGroupMember answers DELETE /groups/{name}/members/{principal}: only
// an operator may remove a Principal from a Group. Removing an absent member
// is a no-op.
//
//	@Summary		Remove a Group member
//	@Description	Removes the named Principal from the named Group. Only an operator may change Group membership: any other caller gets 403 before either name is looked up. For an operator, an unknown Group or Principal is a 404 naming which one. Removing an absent member is a no-op, and the route answers 204.
//	@Tags			groups
//	@Security		bearerAuth
//	@Param			name		path	string	true	"Group name"
//	@Param			principal	path	string	true	"Principal name"
//	@Success		204			"No Content"
//	@Failure		401			{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		403			{object}	handler.ErrorResponse	"The caller is not an operator"
//	@Failure		404			{object}	handler.ErrorResponse	"No Group or Principal with that name; the message names which"
//	@Failure		500			{object}	handler.ErrorResponse	"Internal server error; a failed API key check answers the router's error body instead"
//	@Router			/groups/{name}/members/{principal} [delete]
func (h *PrincipalHandler) RemoveGroupMember(w http.ResponseWriter, r *http.Request) {
	if err := h.service.EnsureOperator(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.service.RemoveGroupMember(r.Context(), chi.URLParam(r, "name"), chi.URLParam(r, "principal")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
