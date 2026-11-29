package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/db"
	werrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
	"github.com/phongnd2802/trelis/internal/utils"
)

// principalService implements PrincipalService over the Principal and API
// key repositories. Use cases that look a name up and then write run in one
// transaction (ADR-0007).
type principalService struct {
	store      db.Store
	principals interfaces.PrincipalRepository
	keys       interfaces.APIKeyRepository
}

// NewPrincipalService returns the Principal use cases: the admin CLI's,
// GET /me, and the operator's Group membership changes.
func NewPrincipalService(store db.Store, principals interfaces.PrincipalRepository,
	keys interfaces.APIKeyRepository,
) interfaces.PrincipalService {
	return &principalService{store: store, principals: principals, keys: keys}
}

func (s *principalService) CreatePrincipal(ctx context.Context, name string, operator bool) (types.Principal, error) {
	return s.principals.CreatePrincipal(ctx, name, operator)
}

// SetOperator makes the named Principal an operator, or no longer one.
func (s *principalService) SetOperator(ctx context.Context, principal string, operator bool) error {
	p, err := s.principals.GetPrincipalByName(ctx, principal)
	if err != nil {
		return err
	}
	return s.principals.SetOperator(ctx, p.ID, operator)
}

// EnsureOperator returns a forbidden error unless the caller is an operator.
func (s *principalService) EnsureOperator(ctx context.Context) error {
	_, err := operator(ctx)
	return err
}

func (s *principalService) CreateGroup(ctx context.Context, name string) (types.Group, error) {
	return s.principals.CreateGroup(ctx, name)
}

// AddMember puts the named Principal in the named Group for the admin CLI.
func (s *principalService) AddMember(ctx context.Context, group, principal string) error {
	_, _, err := s.changeMembership(ctx, group, principal, s.principals.AddMember)
	return err
}

// RemoveMember takes the named Principal out of the named Group for the admin
// CLI.
func (s *principalService) RemoveMember(ctx context.Context, group, principal string) error {
	_, _, err := s.changeMembership(ctx, group, principal, s.principals.RemoveMember)
	return err
}

// changeMembership resolves both names and changes the membership in one
// transaction, returning the IDs so an API change can be logged without names.
func (s *principalService) changeMembership(ctx context.Context, group, principal string,
	change func(context.Context, uuid.UUID, uuid.UUID) error,
) (uuid.UUID, uuid.UUID, error) {
	var groupID, principalID uuid.UUID
	err := s.store.ExecTx(ctx, func(ctx context.Context) error {
		var err error
		groupID, principalID, err = s.memberIDs(ctx, group, principal)
		if err != nil {
			return err
		}
		return change(ctx, groupID, principalID)
	})
	return groupID, principalID, err
}

// memberIDs looks the Group and Principal up in ctx's transaction, so a
// missing name leaves the membership untouched.
func (s *principalService) memberIDs(ctx context.Context, group, principal string) (uuid.UUID, uuid.UUID, error) {
	g, err := s.principals.GetGroupByName(ctx, group)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	p, err := s.principals.GetPrincipalByName(ctx, principal)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return g.ID, p.ID, nil
}

// AddGroupMember adds a member for the operator in ctx, logging IDs only.
func (s *principalService) AddGroupMember(ctx context.Context, group, principal string) error {
	op, err := operator(ctx)
	if err != nil {
		return err
	}
	groupID, principalID, err := s.changeMembership(ctx, group, principal, s.principals.AddMember)
	if err != nil {
		return membershipErr(err)
	}
	logger.Ctx(ctx).Info("group member added",
		zap.Stringer("group", groupID),
		zap.Stringer("principal", principalID),
		zap.Stringer("operator", op.ID))
	return nil
}

// RemoveGroupMember removes a member for the operator in ctx, logging IDs
// only.
func (s *principalService) RemoveGroupMember(ctx context.Context, group, principal string) error {
	op, err := operator(ctx)
	if err != nil {
		return err
	}
	groupID, principalID, err := s.changeMembership(ctx, group, principal, s.principals.RemoveMember)
	if err != nil {
		return membershipErr(err)
	}
	logger.Ctx(ctx).Info("group member removed",
		zap.Stringer("group", groupID),
		zap.Stringer("principal", principalID),
		zap.Stringer("operator", op.ID))
	return nil
}

// operator returns the caller when it is an operator. The check runs before
// any name is looked up, so a non-operator learns nothing about which Groups
// exist.
func operator(ctx context.Context) (types.Principal, error) {
	p, err := caller(ctx)
	if err != nil {
		return types.Principal{}, err
	}
	if !p.Operator {
		return types.Principal{}, werrors.NewForbiddenError("Only an operator can change Group membership")
	}
	return p, nil
}

// membershipErr turns an unknown Group or Principal into the not-found error
// the HTTP API answers, naming the missing one the way the repository does.
func membershipErr(err error) error {
	if errors.Is(err, repository.ErrGroupNotFound) || errors.Is(err, repository.ErrPrincipalNotFound) {
		return werrors.NewNotFoundError(err.Error())
	}
	return err
}

func (s *principalService) CreateAPIKey(ctx context.Context, principal string) (types.APIKey, string, error) {
	key := utils.GenerateAPIKey()
	var issued types.APIKey
	err := s.store.ExecTx(ctx, func(ctx context.Context) error {
		p, err := s.principals.GetPrincipalByName(ctx, principal)
		if err != nil {
			return err
		}
		issued, err = s.keys.CreateAPIKey(ctx, p.ID, utils.HashAPIKey(key))
		return err
	})
	if err != nil {
		return types.APIKey{}, "", err
	}
	return issued, key, nil
}

func (s *principalService) ListAPIKeys(ctx context.Context, principal string) ([]types.APIKey, error) {
	p, err := s.principals.GetPrincipalByName(ctx, principal)
	if err != nil {
		return nil, err
	}
	return s.keys.ListAPIKeys(ctx, p.ID)
}

func (s *principalService) RevokeAPIKey(ctx context.Context, id uuid.UUID) error {
	return s.keys.RevokeAPIKey(ctx, id)
}

func (s *principalService) GetCurrentPrincipal(ctx context.Context) (types.Principal, error) {
	return caller(ctx)
}
