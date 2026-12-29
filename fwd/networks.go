package fwd

import (
	"context"
	"errors"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/session"
)

// Networks lists every network the login can see.
func (s *Session) Networks(ctx context.Context) ([]ports.Network, error) {
	nets, _, err := s.Client.Networks.List(ctx)
	if err == nil {
		s.Annotate(intp(len(nets)), false)
	}
	return nets, err
}

// CreateWorkspace creates a workspace network under a parent (never under another workspace; Forward refuses).
func (s *Session) CreateWorkspace(ctx context.Context, parentID string, req ports.WorkspaceNetworkRequest) (*ports.Network, error) {
	n, _, err := s.Client.Networks.CreateWorkspace(ctx, parentID, req)
	return n, err
}

// DeleteNetwork deletes a network and returns its last representation. Callers must only pass a workspace they created.
func (s *Session) DeleteNetwork(ctx context.Context, networkID string) error {
	if s.NetworkDeleter != nil {
		err := s.NetworkDeleter(ctx, networkID)
		if !errors.Is(err, ErrDeletionRefused) { // a refusal by the host means nothing was sent
			session.NoteHostDelete(ctx, "network", networkID, err)
		}
		return err
	}
	return s.deleteNetworkDirect(ctx, networkID)
}

// DeleteOrganization deletes an organization through the OrganizationDeleter seam, or (CLI build only) directly.
func (s *Session) DeleteOrganization(ctx context.Context, orgID string) error {
	if s.OrganizationDeleter != nil {
		err := s.OrganizationDeleter(ctx, orgID)
		if !errors.Is(err, ErrOrganizationDeletionRefused) {
			session.NoteHostDelete(ctx, "organization", orgID, err)
		}
		return err
	}
	return s.deleteOrganizationDirect(ctx, orgID)
}

// AddEndpoints adds endpoints of one type to a network.
func (s *Session) AddEndpoints(ctx context.Context, networkID, endpointType string, eps []ports.Endpoint) error {
	_, err := s.Client.Endpoints.AddBatch(ctx, networkID, endpointType, eps)
	return err
}
