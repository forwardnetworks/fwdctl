package fwd

import (
	"context"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

func propertyStrings(p ports.PropertyValues) map[string]string {
	out := make(map[string]string, len(p))
	for k, v := range p {
		out[strings.ToLower(string(k))] = ports.PropertyValueString(v)
	}
	return out
}

// EffectiveOrgConfig reads only the effective values (one request): the property names are lower case, the values as Forward serialises them. It is what a skill
// that needs one or two properties reads, instead of the five views OrgConfig takes.
func (s *Session) EffectiveOrgConfig(ctx context.Context) (map[string]string, error) {
	p, _, err := s.Client.Properties.Current(ctx, ports.PropertyFilterOff)
	if err != nil {
		return nil, err
	}
	return propertyStrings(p), nil
}

// OrgConfig reads the five views. It never returns an error: each failed read is recorded in Errs.
func (s *Session) OrgConfig(ctx context.Context) OrgConfig {
	c := OrgConfig{Errs: map[string]string{}}
	read := func(name string, dst *map[string]string, get func() (ports.PropertyValues, *ports.Response, error)) {
		p, _, err := get()
		if err != nil {
			c.Errs[name] = err.Error()
			return
		}
		*dst = propertyStrings(p)
	}
	read("effective", &c.Effective, func() (ports.PropertyValues, *ports.Response, error) {
		return s.Client.Properties.Current(ctx, ports.PropertyFilterOff)
	})
	read("configured", &c.Configured, func() (ports.PropertyValues, *ports.Response, error) {
		return s.Client.Properties.Current(ctx, ports.PropertyFilterConfigured)
	})
	read("overridden", &c.Overridden, func() (ports.PropertyValues, *ports.Response, error) {
		return s.Client.Properties.Current(ctx, ports.PropertyFilterOverridden)
	})
	read("nondefault", &c.NonDefault, func() (ports.PropertyValues, *ports.Response, error) {
		return s.Client.Properties.Current(ctx, ports.PropertyFilterNondefault)
	})
	read("global", &c.Global, func() (ports.PropertyValues, *ports.Response, error) {
		return s.Client.Properties.Global(ctx, ports.PropertyFilterOff)
	})
	return c
}

// SetOrgProperty sets an organization override for the login's own organization (PUT /api/config/{property}; needs the organization-settings permission).
func (s *Session) SetOrgProperty(ctx context.Context, name, value string) error {
	_, _, err := s.Client.Properties.SetCurrent(ctx, ports.OrgProperty(strings.ToLower(name)), value)
	return err
}

// ClearOrgProperty removes the organization's override, so the deployment default applies again (DELETE /api/config/{property}).
func (s *Session) ClearOrgProperty(ctx context.Context, name string) error {
	_, err := s.Client.Properties.ClearCurrent(ctx, ports.OrgProperty(strings.ToLower(name)))
	return err
}

// OrgConfigFor reads another organization's configuration through the Forward-support routes (GET /api/orgs/{id}/config) plus the deployment defaults. Effective and Configured are
// required: a login without support permission gets a 403 there and Effective stays nil with the reason in Errs. It never writes and never touches global-config.
func (s *Session) OrgConfigFor(ctx context.Context, orgID string) OrgConfig {
	c := OrgConfig{Errs: map[string]string{}}
	if p, _, err := s.Client.Properties.Organization(ctx, orgID, ports.PropertyFilterOff); err != nil {
		c.Errs["effective"] = err.Error()
		return c
	} else {
		c.Effective = propertyStrings(p)
	}
	if p, _, err := s.Client.Properties.Organization(ctx, orgID, ports.PropertyFilterConfigured); err != nil {
		c.Errs["configured"] = err.Error()
	} else {
		c.Configured = propertyStrings(p)
	}
	if p, _, err := s.Client.Properties.Global(ctx, ports.PropertyFilterOff); err != nil {
		c.Errs["global"] = err.Error()
	} else {
		c.Global = propertyStrings(p)
	}
	return c
}

// OrgName is the name of the organization with this id, from the organization list ("" when the login cannot list it or the id is not there).
func (s *Session) OrgName(ctx context.Context, orgID string) string {
	orgs, _, err := s.Client.Organizations.List(ctx)
	if err != nil {
		return ""
	}
	for _, o := range orgs {
		if string(o.ID) == orgID {
			return o.Name
		}
	}
	return ""
}

// SetOrgPropertyFor sets an override on another organization (PUT /api/orgs/{id}/config/{property}; needs Forward support permission).
func (s *Session) SetOrgPropertyFor(ctx context.Context, orgID, name, value string) error {
	_, _, err := s.Client.Properties.SetOrganization(ctx, orgID, ports.OrgProperty(strings.ToLower(name)), value)
	return err
}

// ClearOrgPropertyFor removes another organization's override (DELETE /api/orgs/{id}/config/{property}).
func (s *Session) ClearOrgPropertyFor(ctx context.Context, orgID, name string) error {
	_, err := s.Client.Properties.ClearOrganization(ctx, orgID, ports.OrgProperty(strings.ToLower(name)))
	return err
}

// EffectiveOrgConfigFor reads another organization's effective values (one request).
func (s *Session) EffectiveOrgConfigFor(ctx context.Context, orgID string) (map[string]string, error) {
	p, _, err := s.Client.Properties.Organization(ctx, orgID, ports.PropertyFilterOff)
	if err != nil {
		return nil, err
	}
	return propertyStrings(p), nil
}

// predictFlagProperties are the Forward org properties that say which Predict models are on. They are the only properties a network-limited session (FWDCTL_ALLOW_NETWORKS) may read, one at a time
// (GET /api/config/{PROPERTY}); the whole map (GET /api/config) also holds the organization's IP allow-list and password policy and stays refused there. Unexported so no importer can widen the guard.
var predictFlagProperties = []string{"PREDICT_MODELING", "PREDICT_MODEL_BGP", "PREDICT_MODEL_OSPF", "PREDICT_MODEL_CONFIG", "PREDICT_MODEL_CROSS_PROTOCOL", "PREDICT_MODEL_ISIS", "PREDICT_MODEL_OMP", "PREDICT_MODEL_EXT_ADV", "FIREWALL_PREDICT"}

// PredictFlagProperties returns a copy of the Predict flag property names (upper case, as Forward spells them).
func PredictFlagProperties() []string { return slices.Clone(predictFlagProperties) }

// PredictFlags reads the Predict flags one property at a time. The names are lower case, as OrgConfig.Effective has them. A flag that could not be read is absent and named in errs with Forward's reason;
// a property this Forward does not define (an older release) is absent and not an error: the caller's release default says so.
func (s *Session) PredictFlags(ctx context.Context) (values map[string]string, errs map[string]string) {
	values, errs = map[string]string{}, map[string]string{}
	for _, name := range predictFlagProperties {
		raw, _, err := s.Client.Properties.CurrentValue(ctx, ports.OrgProperty(name))
		if err != nil {
			if !ports.IsUnknownOrgProperty(err) {
				errs[strings.ToLower(name)] = err.Error()
			}
			continue
		}
		values[strings.ToLower(name)] = ports.PropertyValueString(raw)
	}
	return values, errs
}
