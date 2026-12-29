package fwd

// What the session port asks for beyond the methods the skills already used: the SDK services, the five calls that are not on an SDK interface, and
// the few values a port cannot take as a field or a package name.

import (
	"context"
	"errors"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/session"
)

var _ session.Session = (*Session)(nil)

// API is the SDK services of the session's client.
func (s *Session) API() *session.API {
	c := s.Client
	if c == nil {
		return &session.API{}
	}
	return &session.API{
		AccessControl:           c.AccessControl,
		AuditLogs:               c.AuditLogs,
		Backups:                 c.Backups,
		Banners:                 c.Banners,
		CVEIndex:                c.CVEIndex,
		ClassicDevices:          c.ClassicDevices,
		CloudAccounts:           c.CloudAccounts,
		CloudManagedSetups:      c.CloudManagedSetups,
		CollectionSchedules:     c.CollectionSchedules,
		CollectorTasks:          c.CollectorTasks,
		Collectors:              c.Collectors,
		ConnectivityTests:       c.ConnectivityTests,
		ControllerManagedSetups: c.ControllerManagedSetups,
		Credentials:             c.Credentials,
		CustomCommandGroups:     c.CustomCommandGroups,
		Dashboards:              c.Dashboards,
		DataConnectors:          c.DataConnectors,
		DataFiles:               c.DataFiles,
		Decorators:              c.Decorators,
		DeviceDiscovery:         c.DeviceDiscovery,
		DeviceTags:              c.DeviceTags,
		Devices:                 c.Devices,
		Diffs:                   c.Diffs,
		EdgeAssets:              c.EdgeAssets,
		Endpoints:               c.Endpoints,
		Integrations:            c.Integrations,
		Jobs:                    c.Jobs,
		JumpServers:             c.JumpServers,
		Licensing:               c.Licensing,
		Locations:               c.Locations,
		NQE:                     c.NQE,
		NQERepository:           c.NQERepository,
		NetworkMaps:             c.NetworkMaps,
		Networks:                c.Networks,
		Organizations:           c.Organizations,
		Performance:             c.Performance,
		Predict:                 c.Predict,
		Properties:              c.Properties,
		Proxies:                 c.Proxies,
		Routing:                 c.Routing,
		SAML:                    c.SAML,
		SaseSetups:              c.SaseSetups,
		Scorecards:              c.Scorecards,
		Snapshots:               c.Snapshots,
		SoftwareCentral:         c.SoftwareCentral,
		ThreatExposure:          c.ThreatExposure,
		Topology:                c.Topology,
		Trace:                   c.Trace,
		TrustedCertificates:     c.TrustedCertificates,
		Users:                   c.Users,
		Version:                 c.Version,
		Vulnerabilities:         c.Vulnerabilities,
		Webhooks:                c.Webhooks,
	}
}

// SupportSession is SupportOrSelf through the port.
func (s *Session) SupportSession() (session.Session, bool) { return s.SupportOrSelf() }

// WriteRetries is RetryWrites, which a port cannot take as a field.
func (s *Session) WriteRetries() bool { return s.RetryWrites }

// Host is the machine's files and environment this session was given (Config.Host); never nil. Without one it is the none-host.
func (s *Session) Host() session.Host {
	if s == nil || s.host == nil {
		return session.NoHost()
	}
	return s.host
}

// ReadSecret reads a secret through the session's host: a session without one reads neither a file nor an environment variable.
func (s *Session) ReadSecret(file, env string) (Secret, error) {
	return readSecretFrom(s.Host(), file, env)
}

// DeletionRefused says err is ErrDeletionRefused: the host refused a network deletion.
func (s *Session) DeletionRefused(err error) bool { return errors.Is(err, ErrDeletionRefused) }

// DecoratorsGet is Client.Decorators.Get.
func (s *Session) DecoratorsGet(ctx context.Context, name string) (*ports.Decorator, *ports.Response, error) {
	return s.Client.Decorators.Get(ctx, name)
}

// PropertiesDescribeOrganization is Client.Properties.DescribeOrganization.
func (s *Session) PropertiesDescribeOrganization(ctx context.Context, orgID string) (*session.OrganizationPropertyCatalog, *ports.Response, error) {
	return s.Client.Properties.DescribeOrganization(ctx, orgID)
}

// PredictBGPAdvertisementReadinessFor is Client.Predict.BGPAdvertisementReadinessFor.
func (s *Session) PredictBGPAdvertisementReadinessFor(ctx context.Context, networkID string, deviceNames []string) ([]*session.BGPReadiness, *ports.Response, error) {
	return s.Client.Predict.BGPAdvertisementReadinessFor(ctx, networkID, deviceNames)
}

// PerformanceReadiness is Client.Performance.Readiness.
func (s *Session) PerformanceReadiness(ctx context.Context, networkID string) (*session.PerformanceReadiness, *ports.Response, error) {
	return s.Client.Performance.Readiness(ctx, networkID)
}

// PerformanceUploadPayload is Client.Performance.UploadPayload.
func (s *Session) PerformanceUploadPayload(ctx context.Context, networkID, collectorUsername, collectorPassword string, payload session.PerformancePayload) (*ports.Response, error) {
	return s.Client.Performance.UploadPayload(ctx, networkID, collectorUsername, collectorPassword, payload)
}

// SetProgress sets Progress, which a port cannot take as a field.
func (s *Session) SetProgress(f ProgressFunc) { s.Progress = f }
