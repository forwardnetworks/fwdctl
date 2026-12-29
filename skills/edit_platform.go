package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const editPlatformName = "edit-platform"

func init() { Register(editPlatformName, editPlatform) }

type editPlatformInput struct {
	Area       string          `json:"area"`
	Action     string          `json:"action"`
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
	Confirm    string          `json:"confirm"`
	Apply      bool            `json:"apply"`
	// SecretFile or SecretEnv names where the one secret of the action is (a password, a key); it is read only when applying, and never appears in the input, the result or the log.
	SecretFile string `json:"secret_file"`
	SecretEnv  string `json:"secret_env"`
}

// editPlatform changes what an administrator sets up for the whole organization: banners, webhooks, trusted certificates, device access labels and backups so far. The body is one `definition` object, every
// change is a dry run unless apply is true, and what cannot be put back needs confirm. It touches no device and no network.
func editPlatform(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in editPlatformInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if bad := secretKeyNamesInDefinition(in.Definition); len(bad) > 0 {
		return result.Result{}, fmt.Errorf("%w: definition has secret-looking field(s) %s: a secret is never put in the input; give secret_file (a path, mode 600) or secret_env (an environment variable name)", ErrInvalidInput, strings.Join(bad, ", "))
	}
	if (in.SecretFile != "" || in.SecretEnv != "") && !platformTakesSecret(in) {
		return result.Result{}, fmt.Errorf("%w: this action takes no secret", ErrInvalidInput)
	}
	cx := result.Context{Scope: "account", State: "current"}
	var plan *networkPlan
	var err error
	switch in.Area {
	case "banners":
		plan, err = planBanner(ctx, s, in)
	case "webhooks":
		plan, err = planWebhook(ctx, s, in)
	case "decorators":
		plan, err = planDecorator(ctx, s, in)
	case "certificates":
		plan, err = planCertificate(ctx, s, in)
	case "access_labels":
		plan, err = planAccessLabel(ctx, s, in)
	case "backups":
		plan, err = planBackup(ctx, s, in)
	case "integrations":
		plan, err = planIntegration(ctx, s, in)
	case "collection_settings":
		plan, err = planCollectionSettings(ctx, s, in)
	case "saml":
		plan, err = planSAML(ctx, s, in)
	case "api_tokens":
		plan, err = planAPIToken(ctx, s, in)
	case "licensing":
		plan, err = planLicense(ctx, s, in)
	case "organizations":
		plan, err = planOrganization(ctx, s, in)
	case "cve_index":
		plan, err = planCVEIndex(ctx, s, in)
	case "collectors":
		plan, err = planPlatformCollector(ctx, s, in)
	case "endpoint_profiles":
		plan, err = planEndpointProfile(ctx, s, in)
	case "performance":
		plan, err = planPerformance(ctx, s, in)
	default:
		return result.Result{}, fmt.Errorf("%w: area must be banners, webhooks, certificates, access_labels, backups, integrations, collection_settings, saml, api_tokens, licensing, organizations, cve_index, collectors, endpoint_profiles or performance", ErrInvalidInput)
	}
	if err != nil {
		return result.Result{}, err
	}
	return finishPlan(ctx, editPlatformName, cx, plan, in.Area, in.Action, in.Apply, in.Confirm)
}

// bannerColors are the names of Forward's banner Color enum, the five the UI's banner manager offers. Forward does not take a CSS color.
var bannerColors = []string{"RED", "ORANGE", "YELLOW", "GREEN", "PURPLE"}

func bannerColor(c string) (string, error) {
	u := strings.ToUpper(strings.TrimSpace(c))
	for _, v := range bannerColors {
		if u == v {
			return u, nil
		}
	}
	return "", fmt.Errorf("%w: background_color %q is not a banner color; Forward takes one of %s", ErrInvalidInput, c, strings.Join(bannerColors, ", "))
}

func planBanner(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	var def struct {
		Enabled         *bool    `json:"enabled"`
		Message         *string  `json:"message"`
		BackgroundColor *string  `json:"background_color"`
		NetworkIDs      []string `json:"network_ids"`
	}
	fields := "enabled, message, background_color, network_ids"
	list := func(ctx context.Context) ([]domain.CustomBanner, error) {
		v, _, err := s.API().Banners.List(ctx)
		return v, err
	}
	switch in.Action {
	case "create":
		if err := decodeDefinition(in.Definition, &def, fields); err != nil {
			return nil, err
		}
		if def.Message == nil || def.BackgroundColor == nil || len(def.NetworkIDs) == 0 {
			return nil, fmt.Errorf("%w: create needs message, background_color and network_ids", ErrInvalidInput)
		}
		color, cerr := bannerColor(*def.BackgroundColor)
		if cerr != nil {
			return nil, cerr
		}
		req := domain.CustomBannerRequest{Enabled: def.Enabled == nil || *def.Enabled, Message: *def.Message, BackgroundColor: color, NetworkIDs: def.NetworkIDs}
		return &networkPlan{target: "create a banner", action: "create_banner", before: nil, after: req, reversible: true,
			undo: "update the banner with enabled=false to hide it, or delete it (action delete, confirm = its id)",
			do:   func(ctx context.Context) error { _, _, err := s.API().Banners.Create(ctx, req); return err },
			verify: func(ctx context.Context) (bool, any, error) {
				bs, err := list(ctx)
				for _, b := range bs {
					if b.Message == req.Message && b.BackgroundColor == req.BackgroundColor {
						return true, nil, nil
					}
				}
				return false, len(bs), err
			}}, nil
	case "update":
		if err := decodeDefinition(in.Definition, &def, fields); err != nil {
			return nil, err
		}
		bs, err := list(ctx)
		if err != nil {
			return nil, err
		}
		for _, cur := range bs {
			if string(cur.ID) != in.Name {
				continue
			}
			next := cur
			if def.Enabled != nil {
				next.Enabled = *def.Enabled
			}
			if def.Message != nil {
				next.Message = *def.Message
			}
			if def.BackgroundColor != nil {
				color, cerr := bannerColor(*def.BackgroundColor)
				if cerr != nil {
					return nil, cerr
				}
				next.BackgroundColor = color
			}
			if def.NetworkIDs != nil {
				next.NetworkIDs = def.NetworkIDs
			}
			before, _ := model.Generic(cur)
			after, _ := model.Generic(next)
			return &networkPlan{target: "update banner " + in.Name, action: "update_banner", before: before, after: after, reversible: true,
				undo: "update the banner again with the before values",
				do:   func(ctx context.Context) error { _, err := s.API().Banners.Replace(ctx, next); return err },
				verify: func(ctx context.Context) (bool, any, error) {
					bs, err := list(ctx)
					for _, b := range bs {
						if b.ID == next.ID {
							return b.Enabled == next.Enabled && b.Message == next.Message && b.BackgroundColor == next.BackgroundColor, b, err
						}
					}
					return false, nil, err
				}}, nil
		}
		return nil, nil
	case "delete":
		bs, err := list(ctx)
		if err != nil {
			return nil, err
		}
		for _, cur := range bs {
			if string(cur.ID) != in.Name {
				continue
			}
			before, _ := model.Generic(cur)
			return &networkPlan{target: "delete banner " + in.Name, action: "delete_banner", before: before, reversible: false, confirm: in.Name,
				undo: "none: create it again from the before values (it gets a new id)",
				do:   func(ctx context.Context) error { _, err := s.API().Banners.Delete(ctx, in.Name); return err },
				verify: func(ctx context.Context) (bool, any, error) {
					l, err := list(ctx)
					for _, b := range l {
						if b.ID == cur.ID {
							return false, b, err
						}
					}
					return true, nil, err
				}}, nil
		}
		return nil, nil
	}
	return nil, fmt.Errorf("%w: banners take action create, update or delete (name is the banner id for update and delete)", ErrInvalidInput)
}

// webhookFields are what an update can change.
type webhookFields struct {
	Name                 *string         `json:"name"`
	Description          *string         `json:"description"`
	URL                  *string         `json:"url"`
	Enabled              *bool           `json:"enabled"`
	DisableSSLValidation *bool           `json:"disable_ssl_validation"`
	EventParams          map[string]any  `json:"event_params"`
	Template             json.RawMessage `json:"template"`
	CredentialType       string          `json:"credential_type"`
	CredentialUsername   string          `json:"credential_username"`
}

func planWebhook(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	if in.Action != "create" && strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("%w: name (the webhook) is required", ErrInvalidInput)
	}
	hooks, _, _, err := s.API().Webhooks.List(ctx)
	if err != nil {
		return nil, err
	}
	var cur *domain.Webhook
	for i := range hooks {
		if hooks[i].Name == in.Name {
			cur = &hooks[i]
		}
	}
	var addresses []string // what an error must not say
	if cur != nil {
		addresses = append(addresses, cur.URL)
	}
	verifyIs := func(want bool, check func(domain.Webhook) bool) func(context.Context) (bool, any, error) {
		return func(ctx context.Context) (bool, any, error) {
			hs, _, _, err := s.API().Webhooks.List(ctx)
			for _, h := range hs {
				if h.Name == in.Name {
					return want && check(h), shownWebhook(h), withoutAddresses(err, addresses...)
				}
			}
			return !want, nil, withoutAddresses(err, addresses...)
		}
	}
	switch in.Action {
	case "create":
		var def struct {
			Name                 string         `json:"name"`
			Description          string         `json:"description"`
			URL                  string         `json:"url"`
			Enabled              *bool          `json:"enabled"`
			DisableSSLValidation bool           `json:"disable_ssl_validation"`
			EventParams          map[string]any `json:"event_params"`
		}
		if err := decodeDefinition(in.Definition, &def, "name, url, description, enabled, disable_ssl_validation, event_params"); err != nil {
			return nil, err
		}
		if def.Name == "" || def.URL == "" {
			return nil, fmt.Errorf("%w: create needs definition name and url", ErrInvalidInput)
		}
		if err := refuseShownAddress(def.URL); err != nil {
			return nil, err
		}
		addresses = append(addresses, def.URL)
		in.Name = def.Name
		for _, h := range hooks {
			if h.Name == def.Name {
				return nil, fmt.Errorf("%w: a webhook named %q already exists; use update", ErrInvalidInput, def.Name)
			}
		}
		req := domain.WebhookRequest{Name: def.Name, Description: def.Description, URL: def.URL, DisableSSLValidation: def.DisableSSLValidation, EventParams: def.EventParams, Enabled: def.Enabled}
		if req.EventParams == nil {
			req.EventParams = map[string]any{}
		}
		return &networkPlan{target: "create webhook " + def.Name, action: "create_webhook", after: shownWebhookRequest(req), reversible: true, undo: "delete the webhook",
			limits: []string{"create sets no credential and no template, and Forward tests the connection at once: against a receiver that requires authentication that first test fails (401) until an update sets the credential (definition credential_type and credential_username, password from secret_file or secret_env); webhook schemas are unpublished by Forward (preview)", webhookAddressLimit},
			do: func(ctx context.Context) error {
				_, err := s.API().Webhooks.Create(ctx, req)
				return withoutAddresses(err, addresses...)
			},
			verify: verifyIs(true, func(domain.Webhook) bool { return true })}, nil
	case "update":
		if cur == nil {
			return nil, nil
		}
		var raw webhookFields
		if err := decodeDefinition(in.Definition, &raw, "name, description, url, enabled, disable_ssl_validation, event_params, template, credential_type, credential_username (the credential's password comes from secret_file or secret_env)"); err != nil {
			return nil, err
		}
		withSecret := in.SecretFile != "" || in.SecretEnv != ""
		if withSecret && (raw.CredentialUsername == "" || raw.CredentialType == "") {
			return nil, fmt.Errorf("%w: a new credential needs definition.credential_type and credential_username beside the password secret (Forward replaces the stored credential; read the type from an existing webhook's credential, it is not guessed)", ErrInvalidInput)
		}
		if !withSecret && raw.CredentialUsername != "" {
			return nil, fmt.Errorf("%w: credential_username needs the password: secret_file or secret_env", ErrInvalidInput)
		}
		if raw.Name == nil && raw.Description == nil && raw.URL == nil && raw.Enabled == nil && raw.DisableSSLValidation == nil && raw.EventParams == nil && len(raw.Template) == 0 && !withSecret {
			return nil, fmt.Errorf("%w: update must change a field or the credential", ErrInvalidInput)
		}
		if raw.URL != nil {
			if err := refuseShownAddress(*raw.URL); err != nil {
				return nil, err
			}
			addresses = append(addresses, *raw.URL)
		}
		def := domain.WebhookPatch{Name: raw.Name, Description: raw.Description, URL: raw.URL, Enabled: raw.Enabled, DisableSSLValidation: raw.DisableSSLValidation, EventParams: raw.EventParams, Template: raw.Template}
		before := shownWebhook(*cur)
		if err := refuseLostValues(before, raw); err != nil {
			return nil, err
		}
		limits := []string{}
		if raw.URL != nil || raw.DisableSSLValidation != nil || withSecret {
			limits = append(limits, "Forward re-tests the connection when the url, SSL validation or credential changes")
		}
		limits = append(limits, webhookAddressLimit)
		if raw.URL != nil && *raw.URL == cur.URL {
			limits = append(limits, "the address given is the one that Forward has")
		} else if raw.URL != nil && !wholeWebhookAddress(cur.URL) {
			limits = append(limits, webhookMoved)
		}
		after := map[string]any{"fields": shownWebhookFields(raw)}
		if withSecret {
			after["credential_password"] = model.SecretFromString("x")
		}
		newName := in.Name
		if raw.Name != nil {
			newName = *raw.Name
		}
		reversible, undo := webhookUndo(newName, *cur, before, raw, withSecret)
		return &networkPlan{target: "update webhook " + in.Name, action: "update_webhook", before: before, after: after, reversible: reversible, undo: undo, limits: limits,
			do: func(ctx context.Context) error {
				if withSecret {
					pw, err := needSecretFor(s, in)
					if err != nil {
						return err
					}
					def.Credential = &domain.WebhookCredentialRequest{Type: raw.CredentialType, Username: raw.CredentialUsername, Password: pw}
				}
				_, err := s.API().Webhooks.Update(ctx, in.Name, def)
				return withoutAddresses(err, addresses...)
			},
			verify: func(ctx context.Context) (bool, any, error) {
				hs, _, _, err := s.API().Webhooks.List(ctx)
				for _, h := range hs {
					if h.Name == newName {
						return (raw.URL == nil || h.URL == *raw.URL) && (raw.Enabled == nil || h.Enabled == *raw.Enabled) && (raw.Description == nil || h.Description == *raw.Description), shownWebhook(h), withoutAddresses(err, addresses...)
					}
				}
				return false, nil, withoutAddresses(err, addresses...)
			}}, nil
	case "delete":
		if cur == nil {
			return nil, nil
		}
		before := shownWebhook(*cur)
		again := "the credentials, the template and whatever else before does not show"
		if !wholeWebhookAddress(cur.URL) {
			again = "the address, " + again
		}
		return &networkPlan{target: "delete webhook " + in.Name, action: "delete_webhook", before: before, reversible: false, confirm: in.Name,
			undo: "none: create it again from the before values; " + again + " must be entered again", limits: []string{webhookAddressLimit},
			do: func(ctx context.Context) error {
				_, err := s.API().Webhooks.Delete(ctx, in.Name)
				return withoutAddresses(err, addresses...)
			},
			verify: verifyIs(false, nil)}, nil
	}
	return nil, fmt.Errorf("%w: webhooks take action create, update or delete", ErrInvalidInput)
}

func planCertificate(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	certs, _, err := s.API().TrustedCertificates.List(ctx)
	if err != nil {
		return nil, err
	}
	has := func(name string) *domain.TrustedCertificate {
		for i := range certs {
			if certs[i].Name == name {
				return &certs[i]
			}
		}
		return nil
	}
	present := func(name string, want bool) func(context.Context) (bool, any, error) {
		return func(ctx context.Context) (bool, any, error) {
			cs, _, err := s.API().TrustedCertificates.List(ctx)
			for _, c := range cs {
				if c.Name == name {
					return want, nil, err
				}
			}
			return !want, nil, err
		}
	}
	switch in.Action {
	case "add":
		var def struct {
			Name        string `json:"name"`
			Certificate string `json:"certificate"`
		}
		if err := decodeDefinition(in.Definition, &def, "name, certificate (PEM text)"); err != nil {
			return nil, err
		}
		if def.Name == "" || !strings.Contains(def.Certificate, "BEGIN CERTIFICATE") {
			return nil, fmt.Errorf("%w: add needs name and a PEM certificate", ErrInvalidInput)
		}
		if has(def.Name) != nil {
			return nil, fmt.Errorf("%w: a trusted certificate named %q already exists", ErrInvalidInput, def.Name)
		}
		return &networkPlan{target: "add trusted certificate " + def.Name, action: "add_trusted_certificate", after: map[string]any{"name": def.Name}, reversible: true, undo: "delete it",
			limits: []string{"collectors do not trust it until action apply pushes the certificates; applying restarts every collector it reaches"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().TrustedCertificates.Add(ctx, domain.NewTrustedCertificateRequest{Name: def.Name, Certificate: def.Certificate})
				return err
			}, verify: present(def.Name, true)}, nil
	case "delete":
		c := has(in.Name)
		if c == nil {
			return nil, nil
		}
		before, _ := model.Generic(c)
		return &networkPlan{target: "delete trusted certificate " + in.Name, action: "delete_trusted_certificate", before: before, reversible: true, undo: "add it again from the before certificate",
			limits: []string{"collectors keep trusting it until action apply pushes the change"},
			do: func(ctx context.Context) error {
				_, err := s.API().TrustedCertificates.Delete(ctx, in.Name)
				return err
			},
			verify: present(in.Name, false)}, nil
	case "apply":
		return &networkPlan{target: "push the trusted certificates to every collector (each restarts)", action: "apply_trusted_certificates", after: map[string]any{"certificates": len(certs)}, reversible: false, confirm: "apply",
			undo:   "none: a collector restart cannot be undone; push again after changing the certificates",
			limits: []string{"starts collector tasks and returns; it does not wait for them, so completion is not proven"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().TrustedCertificates.Apply(ctx)
				if domain.IsTrustedCertificateApplyInProgress(err) {
					return nil
				}
				return err
			}}, nil
	}
	return nil, fmt.Errorf("%w: certificates take action add, delete or apply", ErrInvalidInput)
}

func planAccessLabel(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	labels, _, err := s.API().AccessControl.ListDeviceAccessLabels(ctx)
	if err != nil {
		return nil, err
	}
	find := func(key string) *domain.DeviceAccessLabel {
		for i := range labels {
			if string(labels[i].ID) == key || labels[i].Name == key {
				return &labels[i]
			}
		}
		return nil
	}
	gone := func(id string) func(context.Context) (bool, any, error) {
		return func(ctx context.Context) (bool, any, error) {
			ls, _, err := s.API().AccessControl.ListDeviceAccessLabels(ctx)
			for _, l := range ls {
				if string(l.ID) == id {
					return false, l, err
				}
			}
			return true, nil, err
		}
	}
	var def struct {
		Name        *string  `json:"name"`
		DeviceNames []string `json:"device_names"`
		DeviceGlobs []string `json:"device_globs"`
	}
	fields := "name, device_names, device_globs"
	switch in.Action {
	case "create":
		if err := decodeDefinition(in.Definition, &def, fields); err != nil {
			return nil, err
		}
		if def.Name == nil || len(def.DeviceNames)+len(def.DeviceGlobs) == 0 {
			return nil, fmt.Errorf("%w: create needs name and device_names or device_globs", ErrInvalidInput)
		}
		if find(*def.Name) != nil {
			return nil, fmt.Errorf("%w: a device access label named %q already exists", ErrInvalidInput, *def.Name)
		}
		req := domain.DeviceAccessLabelRequest{Name: *def.Name, DeviceNames: def.DeviceNames, DeviceGlobs: def.DeviceGlobs}
		name := *def.Name
		return &networkPlan{target: "create device access label " + name, action: "create_device_access_label", after: req, reversible: true, undo: "delete it",
			limits: []string{"a label restricts nothing until an access group uses it (edit-access)"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().AccessControl.CreateDeviceAccessLabel(ctx, req)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				ls, _, err := s.API().AccessControl.ListDeviceAccessLabels(ctx)
				for _, l := range ls {
					if l.Name == name {
						return true, nil, err
					}
				}
				return false, len(ls), err
			}}, nil
	case "update":
		cur := find(in.Name)
		if cur == nil {
			return nil, nil
		}
		if err := decodeDefinition(in.Definition, &def, fields); err != nil {
			return nil, err
		}
		if def.Name == nil && def.DeviceNames == nil && def.DeviceGlobs == nil {
			return nil, fmt.Errorf("%w: update must change name, device_names or device_globs", ErrInvalidInput)
		}
		req := domain.DeviceAccessLabelRequest{Name: cur.Name, DeviceNames: cur.DeviceNames, DeviceGlobs: cur.DeviceGlobs}
		if def.Name != nil {
			req.Name = *def.Name
		}
		if def.DeviceNames != nil {
			req.DeviceNames = def.DeviceNames
		}
		if def.DeviceGlobs != nil {
			req.DeviceGlobs = def.DeviceGlobs
		}
		before, _ := model.Generic(cur)
		id := string(cur.ID)
		return &networkPlan{target: "update device access label " + cur.Name, action: "update_device_access_label", before: before, after: req, reversible: true,
			undo:   "update again with the before names and globs",
			limits: []string{"the devices an access group can reach change for every group that uses this label"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().AccessControl.UpdateDeviceAccessLabel(ctx, id, req)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				ls, _, err := s.API().AccessControl.ListDeviceAccessLabels(ctx)
				for _, l := range ls {
					if string(l.ID) == id {
						return l.Name == req.Name && len(l.DeviceNames) == len(req.DeviceNames) && len(l.DeviceGlobs) == len(req.DeviceGlobs), l, err
					}
				}
				return false, nil, err
			}}, nil
	case "delete":
		cur := find(in.Name)
		if cur == nil {
			return nil, nil
		}
		before, _ := model.Generic(cur)
		id := string(cur.ID)
		return &networkPlan{target: "delete device access label " + cur.Name, action: "delete_device_access_label", before: before, reversible: false, confirm: cur.Name,
			undo:   "none: create a label with the before names and globs; it gets a new id and groups must be pointed at it again",
			limits: []string{"groups that used this label lose that restriction; read them with inspect-access first"},
			do: func(ctx context.Context) error {
				_, err := s.API().AccessControl.DeleteDeviceAccessLabel(ctx, id)
				return err
			},
			verify: gone(id)}, nil
	}
	return nil, fmt.Errorf("%w: access_labels take action create, update or delete (name is the label name or id)", ErrInvalidInput)
}

func planBackup(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	storage := domain.StorageTypeInternal
	switch in.Action {
	case "settings":
		var def struct {
			Enabled          *bool   `json:"enabled"`
			BackupTime       *string `json:"backup_time"`
			NumDaysToRetain  *int    `json:"num_days_to_retain"`
			IncludeSnapshots *bool   `json:"include_snapshots"`
		}
		if err := decodeDefinition(in.Definition, &def, "enabled, backup_time, num_days_to_retain, include_snapshots"); err != nil {
			return nil, err
		}
		if def.Enabled == nil && def.BackupTime == nil && def.NumDaysToRetain == nil && def.IncludeSnapshots == nil {
			return nil, fmt.Errorf("%w: settings must change at least one field", ErrInvalidInput)
		}
		cur, _, err := s.API().Backups.GetSettings(ctx, storage)
		if err != nil {
			return nil, err
		}
		before, _ := model.Generic(cur)
		patch := domain.BackupSettingsPatch{Enabled: def.Enabled, BackupTime: def.BackupTime, NumDaysToRetain: def.NumDaysToRetain, IncludeSnapshots: def.IncludeSnapshots}
		return &networkPlan{target: "change the scheduled backup settings", action: "update_backup_settings", before: before, after: def, reversible: true, undo: "update again with the before values",
			limits: []string{"internal storage settings only; S3 storage is a separate action", "needs the system administrator role; Forward answers 403 otherwise"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().Backups.UpdateSettings(ctx, storage, patch)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				got, _, err := s.API().Backups.GetSettings(ctx, storage)
				return err == nil && got != nil && patchShows(patch, got), got, err
			}}, nil
	case "s3_storage":
		var def struct {
			AccessKey                 *string `json:"access_key"`
			BucketName                *string `json:"bucket_name"`
			ServiceEndpoint           *string `json:"service_endpoint"`
			DisableSSLValidation      *bool   `json:"disable_ssl_validation"`
			Certificate               *string `json:"certificate"`
			WriteOnly                 *bool   `json:"write_only"`
			DisableChecksumValidation *bool   `json:"disable_checksum_validation"`
		}
		if err := decodeDefinition(in.Definition, &def, "access_key, bucket_name, service_endpoint, disable_ssl_validation, certificate, write_only, disable_checksum_validation (the secret key comes from secret_file or secret_env)"); err != nil {
			return nil, err
		}
		withSecret := in.SecretFile != "" || in.SecretEnv != ""
		patch := domain.S3StorageSettingsPatch{AccessKey: def.AccessKey, BucketName: def.BucketName, ServiceEndpoint: def.ServiceEndpoint, DisableSSLValidation: def.DisableSSLValidation,
			Certificate: def.Certificate, WriteOnly: def.WriteOnly, DisableChecksumValidation: def.DisableChecksumValidation}
		if m, _ := model.Generic(patch); len(m.(map[string]any)) == 0 && !withSecret {
			return nil, fmt.Errorf("%w: s3_storage must change a field or rotate the secret key (secret_file or secret_env)", ErrInvalidInput)
		}
		cur, _, err := s.API().Backups.GetS3Storage(ctx)
		if err != nil {
			return nil, err
		}
		before, _ := model.Generic(cur)
		model.RedactSecrets(before)
		after := map[string]any{"fields": def}
		if withSecret {
			after["secret_key"] = model.SecretFromString("x")
		}
		return &networkPlan{target: "change the S3 backup storage settings", action: "update_s3_backup_storage", before: before, after: after, reversible: true,
			undo:   "update again with the before values; the secret key is never read back, so re-enter the earlier one from its source",
			limits: []string{"the secret key is write-only: the read-back checks the other fields only, and does not prove the key works"},
			do: func(ctx context.Context) error {
				if withSecret {
					sec, err := s.ReadSecret(in.SecretFile, in.SecretEnv)
					if err != nil {
						return fmt.Errorf("%w: %v", ErrInvalidInput, err)
					}
					v := strings.TrimSpace(sec.Reveal())
					patch.SecretKey = &v
				}
				_, _, err := s.API().Backups.UpdateS3Storage(ctx, patch)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				got, _, err := s.API().Backups.GetS3Storage(ctx)
				if err != nil || got == nil {
					return false, nil, err
				}
				g, _ := model.Generic(got)
				model.RedactSecrets(g)
				ok := (def.AccessKey == nil || got.AccessKey == *def.AccessKey) && (def.BucketName == nil || got.BucketName == *def.BucketName) &&
					(def.ServiceEndpoint == nil || got.ServiceEndpoint == *def.ServiceEndpoint) && (def.WriteOnly == nil || got.WriteOnly == *def.WriteOnly)
				return ok, g, nil
			}}, nil
	case "trigger":
		var def struct {
			Name             string `json:"name"`
			IncludeSnapshots bool   `json:"include_snapshots"`
		}
		if len(in.Definition) > 0 {
			if err := decodeDefinition(in.Definition, &def, "name, include_snapshots"); err != nil {
				return nil, err
			}
		}
		return &networkPlan{target: "start a backup now", action: "trigger_backup", after: def, reversible: false, confirm: "backup",
			undo:   "none through this skill: the backup can be deleted later (action delete)",
			limits: []string{"starts the backup and returns; it does not wait, so completion is not proven. With include_snapshots it can be large"},
			do: func(ctx context.Context) error {
				_, err := s.API().Backups.Trigger(ctx, domain.BackupTriggerRequest{StorageType: storage, IncludeSnapshots: def.IncludeSnapshots, Name: def.Name})
				return err
			}}, nil
	}
	switch in.Action {
	case "cancel":
		return &networkPlan{target: "cancel the running backup or restore operation", action: "cancel_backup_operation", reversible: false, confirm: "cancel",
			undo: "none: start it again",
			do:   func(ctx context.Context) error { _, err := s.API().Backups.CancelOperation(ctx); return err }}, nil
	case "delete":
		id, perr := strconv.ParseInt(in.Name, 10, 64)
		if perr != nil || id <= 0 {
			return nil, fmt.Errorf("%w: delete needs name = the numeric backup id (inspect-platform area backups)", ErrInvalidInput)
		}
		list, _, err := s.API().Backups.ListBackups(ctx)
		if err != nil {
			return nil, err
		}
		for _, b := range list {
			if b.ID != id {
				continue
			}
			before, _ := model.Generic(b)
			st := b.StorageType
			if st != domain.StorageTypeInternal && st != domain.StorageTypeS3 {
				st = domain.StorageTypeAll
			}
			return &networkPlan{target: fmt.Sprintf("delete backup %d from %s storage", id, st), action: "delete_backup", before: before, reversible: false, confirm: in.Name,
				undo: "none: a deleted backup cannot be restored",
				do:   func(ctx context.Context) error { _, err := s.API().Backups.DeleteBackup(ctx, id, st); return err },
				verify: func(ctx context.Context) (bool, any, error) {
					ls, _, err := s.API().Backups.ListBackups(ctx)
					for _, l := range ls {
						if l.ID == id {
							return false, l, err
						}
					}
					return true, nil, err
				}}, nil
		}
		return nil, nil
	}
	return nil, fmt.Errorf("%w: backups take action settings, s3_storage, trigger, cancel or delete", ErrInvalidInput)
}

// platformTakesSecret says whether the action reads a secret, so a secret given to another action is refused instead of ignored.
func platformTakesSecret(in editPlatformInput) bool {
	switch in.Area {
	case "licensing":
		return in.Action == "apply"
	case "performance":
		return in.Action == "upload"
	case "backups":
		return in.Action == "s3_storage"
	case "webhooks":
		return in.Action == "update"
	case "integrations":
		return (in.Name == "servicenow" && in.Action == "set") || (in.Name == "infoblox" && (in.Action == "create" || in.Action == "update"))
	}
	return false
}

// planIntegration manages the organization's ServiceNow and Infoblox integrations; name picks which. Rapid7 sources belong to a network and are not here yet.
func planIntegration(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	needSecret := func() (string, error) {
		sec, err := s.ReadSecret(in.SecretFile, in.SecretEnv)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		return strings.TrimSpace(sec.Reveal()), nil
	}
	if in.Apply && platformTakesSecret(in) {
		if _, err := needSecret(); err != nil {
			return nil, err
		}
	}
	switch in.Name {
	case "servicenow":
		cur, exists, _, err := s.API().Integrations.GetServiceNow(ctx)
		if err != nil {
			return nil, err
		}
		switch in.Action {
		case "set":
			var def struct {
				InstanceURL       string `json:"instance_url"`
				Username          string `json:"username"`
				Enabled           *bool  `json:"enabled"`
				AutoCreate        bool   `json:"auto_create"`
				AutoCreateImpact  string `json:"auto_create_impact"`
				AutoCreateUrgency string `json:"auto_create_urgency"`
				AutoUpdate        bool   `json:"auto_update"`
			}
			if err := decodeDefinition(in.Definition, &def, "instance_url, username, enabled, auto_create, auto_create_impact, auto_create_urgency, auto_update (the password comes from secret_file or secret_env)"); err != nil {
				return nil, err
			}
			if def.Username == "" || (!exists && def.InstanceURL == "") {
				return nil, fmt.Errorf("%w: set needs username, and instance_url when the integration does not exist yet", ErrInvalidInput)
			}
			if in.SecretFile == "" && in.SecretEnv == "" {
				return nil, fmt.Errorf("%w: set needs the password: secret_file or secret_env", ErrInvalidInput)
			}
			var before any
			if exists {
				before, _ = model.Generic(cur)
			}
			return &networkPlan{target: "set the ServiceNow integration", action: "set_servicenow", before: before,
				after: map[string]any{"fields": def, "password": model.SecretFromString("x")}, reversible: exists,
				undo:   "set it again with the before values and the earlier password from its source (the password is never read back)",
				limits: []string{"the password cannot be read back, so the read-back checks the other fields only; this does not test that ServiceNow accepts the login"},
				do: func(ctx context.Context) error {
					pw, err := needSecret()
					if err != nil {
						return err
					}
					req := domain.ServiceNowIntegrationRequest{InstanceURL: def.InstanceURL, Username: def.Username, Password: pw, Enabled: def.Enabled == nil || *def.Enabled,
						AutoCreate: def.AutoCreate, AutoCreateImpact: def.AutoCreateImpact, AutoCreateUrgency: def.AutoCreateUrgency, AutoUpdate: def.AutoUpdate}
					_, err = s.API().Integrations.PatchServiceNow(ctx, req)
					return err
				},
				verify: func(ctx context.Context) (bool, any, error) {
					got, ok, _, err := s.API().Integrations.GetServiceNow(ctx)
					if err != nil || !ok {
						return false, nil, err
					}
					g, _ := model.Generic(got)
					return got.Username == def.Username && (def.InstanceURL == "" || got.InstanceURL == def.InstanceURL), g, nil
				}}, nil
		case "delete":
			if !exists {
				return nil, nil
			}
			before, _ := model.Generic(cur)
			return &networkPlan{target: "delete the ServiceNow integration", action: "delete_servicenow", before: before, reversible: false, confirm: "servicenow",
				undo: "none: set it up again (the password must be re-entered)",
				do:   func(ctx context.Context) error { _, err := s.API().Integrations.DeleteServiceNow(ctx); return err },
				verify: func(ctx context.Context) (bool, any, error) {
					_, ok, _, err := s.API().Integrations.GetServiceNow(ctx)
					return !ok, nil, err
				}}, nil
		}
		return nil, fmt.Errorf("%w: servicenow takes action set or delete", ErrInvalidInput)
	case "infoblox":
		if in.Action != "create" {
			return planInfobloxChange(ctx, s, in, needSecret)
		}
		var def struct {
			Name      string `json:"name"`
			IPAddress string `json:"ip_address"`
			Username  string `json:"username"`
		}
		if err := decodeDefinition(in.Definition, &def, "name, ip_address, username (the password comes from secret_file or secret_env)"); err != nil {
			return nil, err
		}
		if def.Name == "" || def.IPAddress == "" || def.Username == "" {
			return nil, fmt.Errorf("%w: create needs name, ip_address and username", ErrInvalidInput)
		}
		if in.SecretFile == "" && in.SecretEnv == "" {
			return nil, fmt.Errorf("%w: create needs the password: secret_file or secret_env", ErrInvalidInput)
		}
		existing, _, err := s.API().Integrations.ListInfoblox(ctx)
		if err != nil {
			return nil, err
		}
		for _, e := range existing {
			if e.Name == def.Name {
				return nil, fmt.Errorf("%w: an Infoblox instance named %q already exists", ErrInvalidInput, def.Name)
			}
		}
		return &networkPlan{target: "add Infoblox instance " + def.Name, action: "create_infoblox", after: map[string]any{"fields": def, "password": model.SecretFromString("x")}, reversible: true,
			undo:   "delete it (integrations name infoblox, action delete, name = its instance id)",
			limits: []string{"an instance's address cannot be edited after it is created: delete and create to change it"},
			do: func(ctx context.Context) error {
				pw, err := needSecret()
				if err != nil {
					return err
				}
				_, _, err = s.API().Integrations.CreateInfoblox(ctx, domain.InfobloxInstanceRequest{Name: def.Name, IPAddress: def.IPAddress, Username: def.Username, Password: pw})
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				l, _, err := s.API().Integrations.ListInfoblox(ctx)
				for _, e := range l {
					if e.Name == def.Name {
						return true, nil, err
					}
				}
				return false, len(l), err
			}}, nil
	}
	return nil, fmt.Errorf("%w: integrations name must be servicenow or infoblox", ErrInvalidInput)
}

// patchShows reports whether every field a patch set reads back the same in the settings Forward now holds (both compared as JSON objects, so no field list has to be kept here).
func patchShows(patch, got any) bool {
	pm, _ := model.Generic(patch)
	gm, _ := model.Generic(got)
	p, ok1 := pm.(map[string]any)
	g, ok2 := gm.(map[string]any)
	if !ok1 || !ok2 {
		return false
	}
	for k, v := range p {
		if fmt.Sprint(g[k]) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

// orgRestorable are the organization settings restore_default can clear (send a JSON null, so Forward's default applies and the field reads back unset), by input name, with the wire name and the default shown.
var orgRestorable = map[string]struct{ wire, def string }{
	"max_device_authn_per_second":         {"maxDeviceAuthNPerSecond", fmt.Sprint(domain.DefaultMaxDeviceAuthNPerSecond)},
	"max_command_authz_per_second":        {"maxCommandAuthZPerSecond", fmt.Sprint(domain.DefaultMaxCommandAuthZPerSecond)},
	"max_scan_connections_per_second":     {"maxScanConnectionsPerSecond", fmt.Sprint(domain.DefaultMaxScanConnectionsPerSecond)},
	"device_collection_timeout_minutes":   {"deviceCollectionTimeoutMinutes", fmt.Sprint(domain.DefaultDeviceCollectionTimeoutMinutes)},
	"device_discovery_timeout_minutes":    {"deviceDiscoveryTimeoutMinutes", fmt.Sprint(domain.DefaultDeviceDiscoveryTimeoutMinutes)},
	"general_job_timeout_minutes":         {"generalJobTimeoutMinutes", fmt.Sprint(domain.DefaultGeneralJobTimeoutMinutes)},
	"snapshot_collection_timeout_minutes": {"snapshotCollectionTimeoutMinutes", fmt.Sprint(domain.DefaultSnapshotCollectionTimeoutMinutes)},
	"command_delay_ms":                    {"commandDelayMs", "none (no delay)"},
	"per_device_concurrency_boost":        {"perDeviceConcurrencyBoost", "0"},
	"per_device_snmp_concurrency":         {"perDeviceSnmpConcurrency", fmt.Sprint(domain.DefaultPerDeviceSNMPConcurrency)},
	"collection_retries":                  {"collectionRetries", fmt.Sprint(domain.DefaultCollectionRetries)},
	"collection_retry_delay_ms":           {"collectionRetryDelayMillis", fmt.Sprint(domain.DefaultCollectionRetryDelayMillis)},
	"collection_max_retry_delay_ms":       {"collectionMaxRetryDelayMillis", fmt.Sprint(domain.DefaultCollectionMaxRetryDelayMillis)},
}

func orgRestorableNames() []string {
	out := make([]string, 0, len(orgRestorable))
	for k := range orgRestorable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// planCollectionSettings changes the organization-wide collection limits (name "organization") or one collector's concurrency (name = the collector id).
func planCollectionSettings(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	if in.Action != "set" {
		return nil, fmt.Errorf("%w: collection_settings takes action set", ErrInvalidInput)
	}
	if in.Name == "organization" && hasDisabledCommandEdit(in.Definition) {
		return planDisabledCommands(ctx, s, in)
	}
	if in.Name == "organization" {
		var def struct {
			MaxDeviceAuthNPerSecond     *int     `json:"max_device_authn_per_second"`
			MaxScanConnectionsPerSecond *int     `json:"max_scan_connections_per_second"`
			DeviceCollectionTimeoutMins *int     `json:"device_collection_timeout_minutes"`
			CommandDelayMS              *int     `json:"command_delay_ms"`
			PerDeviceConcurrencyBoost   *int     `json:"per_device_concurrency_boost"`
			PerDeviceSNMPConcurrency    *int     `json:"per_device_snmp_concurrency"`
			CollectionRetries           *int     `json:"collection_retries"`
			CollectionRetryDelayMS      *int     `json:"collection_retry_delay_ms"`
			CollectionMaxRetryDelayMS   *int     `json:"collection_max_retry_delay_ms"`
			RestoreDefault              []string `json:"restore_default"`
		}
		if err := decodeDefinition(in.Definition, &def, "max_device_authn_per_second, max_scan_connections_per_second, device_collection_timeout_minutes, command_delay_ms, per_device_concurrency_boost, per_device_snmp_concurrency, collection_retries, collection_retry_delay_ms, collection_max_retry_delay_ms, restore_default [names to clear]"); err != nil {
			return nil, err
		}
		patch := domain.OrgCollectionSettingsPatch{MaxDeviceAuthNPerSecond: def.MaxDeviceAuthNPerSecond, MaxScanConnectionsPerSecond: def.MaxScanConnectionsPerSecond,
			DeviceCollectionTimeoutMins: def.DeviceCollectionTimeoutMins, CommandDelayMS: def.CommandDelayMS, PerDeviceConcurrencyBoost: def.PerDeviceConcurrencyBoost,
			PerDeviceSNMPConcurrency: def.PerDeviceSNMPConcurrency, CollectionRetries: def.CollectionRetries, CollectionRetryDelayMillis: def.CollectionRetryDelayMS,
			CollectionMaxRetryDelayMillis: def.CollectionMaxRetryDelayMS}
		setNames := map[string]bool{}
		if m, _ := model.Generic(patch); m != nil {
			for k := range m.(map[string]any) {
				setNames[k] = true
			}
		}
		var restoreNotes []string
		for _, name := range def.RestoreDefault {
			r, ok := orgRestorable[name]
			if !ok {
				return nil, fmt.Errorf("%w: restore_default names a setting to clear; %q is not one of %s", ErrInvalidInput, name, strings.Join(orgRestorableNames(), ", "))
			}
			if setNames[r.wire] {
				return nil, fmt.Errorf("%w: %s is both set and restored to its default", ErrInvalidInput, name)
			}
			patch.Clear = append(patch.Clear, r.wire)
			restoreNotes = append(restoreNotes, fmt.Sprintf("%s is cleared (Forward's default %s applies)", name, r.def))
		}
		if len(setNames) == 0 && len(patch.Clear) == 0 {
			return nil, fmt.Errorf("%w: set must change at least one field", ErrInvalidInput)
		}
		cur, _, err := s.API().Collectors.GetOrganizationSettings(ctx)
		if err != nil {
			return nil, err
		}
		before, _ := model.Generic(cur)
		return &networkPlan{target: "change the organization's collection settings", action: "update_org_collection_settings", before: before, after: patch, reversible: true,
			undo:   "set again with the before values",
			limits: append([]string{"applies to the next collection of every network in the organization; a limit set too low slows or fails collections"}, restoreNotes...),
			do: func(ctx context.Context) error {
				_, err := s.API().Collectors.PatchOrganizationSettings(ctx, patch)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				got, _, err := s.API().Collectors.GetOrganizationSettings(ctx)
				return err == nil && patchShows(patch, got), got, err
			}}, nil
	}
	var def struct {
		Concurrency               *int `json:"concurrency"`
		SNMPCollectionConcurrency *int `json:"snmp_collection_concurrency"`
	}
	if err := decodeDefinition(in.Definition, &def, "concurrency, snmp_collection_concurrency"); err != nil {
		return nil, err
	}
	if def.Concurrency == nil && def.SNMPCollectionConcurrency == nil {
		return nil, fmt.Errorf("%w: set must change concurrency or snmp_collection_concurrency", ErrInvalidInput)
	}
	cols, _, err := s.API().Collectors.List(ctx)
	if err != nil {
		return nil, err
	}
	var id string
	for _, c := range cols {
		if string(c.ID) == in.Name || c.Name == in.Name {
			id = string(c.ID)
		}
	}
	if id == "" {
		return nil, nil
	}
	cur, _, err := s.API().Collectors.GetSettings(ctx, id)
	if err != nil {
		return nil, err
	}
	before, _ := model.Generic(cur)
	patch := domain.CollectorCollectionSettingsPatch{Concurrency: def.Concurrency, SNMPCollectionConcurrency: def.SNMPCollectionConcurrency}
	return &networkPlan{target: "change collector " + in.Name + " concurrency", action: "update_collector_settings", before: before, after: patch, reversible: true, undo: "set again with the before values",
		do: func(ctx context.Context) error {
			_, err := s.API().Collectors.PatchSettings(ctx, id, patch)
			return err
		},
		verify: func(ctx context.Context) (bool, any, error) {
			got, _, err := s.API().Collectors.GetSettings(ctx, id)
			return err == nil && patchShows(patch, got), got, err
		}}, nil
}

// planSAML sets the single sign-on configuration. A wrong value can lock people out of the UI, so applying needs confirm and the limits say how to recover.
func planSAML(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	if in.Action != "set" {
		return nil, fmt.Errorf("%w: saml takes action set", ErrInvalidInput)
	}
	var def struct {
		CustomName                 string `json:"custom_name"`
		Enabled                    bool   `json:"enabled"`
		Name                       string `json:"name"`
		EntityID                   string `json:"entity_id"`
		SSORedirectURL             string `json:"sso_redirect_url"`
		VerificationCert           string `json:"verification_cert"`
		DisableAuthNRequestSigning bool   `json:"disable_authn_request_signing"`
	}
	if err := decodeDefinition(in.Definition, &def, "custom_name, enabled, name, entity_id, sso_redirect_url, verification_cert (PEM text), disable_authn_request_signing"); err != nil {
		return nil, err
	}
	if def.CustomName == "" {
		return nil, fmt.Errorf("%w: set needs custom_name (the registration id)", ErrInvalidInput)
	}
	if def.Enabled && (def.EntityID == "" || def.SSORedirectURL == "" || !strings.Contains(def.VerificationCert, "BEGIN CERTIFICATE")) {
		return nil, fmt.Errorf("%w: enabled SAML needs entity_id, sso_redirect_url and verification_cert (PEM text)", ErrInvalidInput)
	}
	cur, _, err := s.API().SAML.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	var before any
	if cur != nil {
		before, _ = model.Generic(cur)
	}
	want := domain.SAMLSettings{CustomName: def.CustomName, SAMLAuthSettings: &domain.SAMLAuthSettings{Enabled: def.Enabled, Name: def.Name, EntityID: def.EntityID,
		SSORedirectURL: def.SSORedirectURL, VerificationCert: def.VerificationCert, DisableAuthNRequestSigning: def.DisableAuthNRequestSigning}}
	shown := map[string]any{"custom_name": def.CustomName, "enabled": def.Enabled, "entity_id": def.EntityID, "sso_redirect_url": def.SSORedirectURL}
	return &networkPlan{target: "set the SAML single sign-on configuration", action: "set_saml", before: before, after: shown, reversible: true, confirm: "saml",
		undo:   "set it again with the before values; if sign-in is broken, an administrator who can still sign in with a password must do it",
		limits: []string{"a wrong entity id, redirect URL or certificate can lock users out of single sign-on; keep an administrator session with a local password open while testing"},
		do:     func(ctx context.Context) error { _, err := s.API().SAML.PutSettings(ctx, want); return err },
		verify: func(ctx context.Context) (bool, any, error) {
			got, _, err := s.API().SAML.GetSettings(ctx)
			if err != nil || got == nil || got.SAMLAuthSettings == nil {
				return false, nil, err
			}
			g, _ := model.Generic(got)
			return got.CustomName == def.CustomName && got.SAMLAuthSettings.Enabled == def.Enabled && got.SAMLAuthSettings.EntityID == def.EntityID, g, nil
		}}, nil
}

// planAPIToken deletes one of this login's own API tokens. Creating one is not offered: Forward shows the new secret once, and a secret is never returned by these skills.
func planAPIToken(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	if in.Action != "delete" {
		return nil, fmt.Errorf("%w: api_tokens takes action delete (creating a token would return its secret, which these skills never do; create it in the Forward UI)", ErrInvalidInput)
	}
	toks, _, err := s.API().Users.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range toks {
		if t.Name != in.Name {
			continue
		}
		limits := []string{"only this login's own tokens; nothing that used the token can sign in after this"}
		if u := hostEnv(s, "FORWARD_USERNAME"); u != "" && u == t.AccessKey {
			limits = append(limits, "THIS session signs in with this token: deleting it ends this session's access")
		}
		before, _ := model.Generic(t)
		return &networkPlan{target: "delete API token " + t.Name, action: "delete_api_token", before: before, reversible: false, confirm: t.Name,
			undo: "none: a new token has a new secret; create one in the Forward UI and give it to whatever used this one", limits: limits,
			do: func(ctx context.Context) error { _, err := s.API().Users.DeleteToken(ctx, in.Name); return err },
			verify: func(ctx context.Context) (bool, any, error) {
				ts, _, err := s.API().Users.ListTokens(ctx)
				for _, x := range ts {
					if x.Name == in.Name {
						return false, x, err
					}
				}
				return true, nil, err
			}}, nil
	}
	return nil, nil
}

// planLicense applies a signed license key. The key is read from the secret, decoded first (a read) so the dry run says what it is, and never returned.
func planLicense(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	if in.Action == "activate" {
		return planLicenseActivate(ctx, s, in)
	}
	if in.Action != "apply" {
		return nil, fmt.Errorf("%w: licensing takes action apply or activate", ErrInvalidInput)
	}
	if in.SecretFile == "" && in.SecretEnv == "" {
		return nil, fmt.Errorf("%w: apply needs the license key: secret_file or secret_env", ErrInvalidInput)
	}
	sec, err := s.ReadSecret(in.SecretFile, in.SecretEnv)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	key := strings.TrimSpace(sec.Reveal())
	dec, _, err := s.API().Licensing.Decode(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("Forward could not decode the license key, so nothing was planned: %w", err)
	}
	after, _ := model.Generic(dec)
	limits := []string{"the key is read from the secret and decoded (a read) even in the dry run; it is never returned"}
	var before any
	unconfirmable := ""
	cur, _, lerr := s.API().Licensing.List(ctx)
	if lerr == nil {
		before, _ = model.Generic(cur)
		limits = append(limits, "the licenses listed before are not removed by this")
	} else {
		before = "unknown: the licenses could not be read: " + lerr.Error()
		unconfirmable = "the licenses held before could not be read, so no count can show what this changed (" + lerr.Error() + "); read them now (inspect-platform)"
		limits = append(limits, "the licenses held before could not be listed ("+lerr.Error()+"), so after an apply the result is unknown: no count can confirm it")
	}
	return &networkPlan{target: "apply a license key", action: "apply_license", before: before, after: after, reversible: false, confirm: "license",
		undo:   "none through these skills: an applied license cannot be withdrawn here; apply the earlier key again if it is still valid",
		limits: limits, unconfirmable: unconfirmable,
		do: func(ctx context.Context) error { _, _, err := s.API().Licensing.Apply(ctx, key); return err },
		verify: func(ctx context.Context) (bool, any, error) {
			got, _, err := s.API().Licensing.List(ctx)
			g, _ := model.Generic(got)
			return err == nil && len(got) >= len(cur), g, err
		}}, nil
}

// planOrganization creates, renames, enables or disables, and deletes organizations of a multi-organization deployment (the role needed is Forward's platform administrator).
func planOrganization(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	orgs, _, err := s.API().Organizations.List(ctx)
	if err != nil {
		return nil, err
	}
	find := func(key string) *domain.Organization {
		for i := range orgs {
			if string(orgs[i].ID) == key || orgs[i].Name == key {
				return &orgs[i]
			}
		}
		return nil
	}
	state := func(id string, check func(domain.Organization) bool) func(context.Context) (bool, any, error) {
		return func(ctx context.Context) (bool, any, error) {
			os, _, err := s.API().Organizations.List(ctx)
			for _, o := range os {
				if string(o.ID) == id {
					g, _ := model.Generic(o)
					return check(o), g, err
				}
			}
			return check(domain.Organization{}), nil, err
		}
	}
	switch in.Action {
	case "create":
		var def struct {
			Name   string `json:"name"`
			Type   string `json:"type"`
			OnPrem *bool  `json:"on_prem"`
		}
		if err := decodeDefinition(in.Definition, &def, "name, type, on_prem"); err != nil {
			return nil, err
		}
		if strings.TrimSpace(def.Name) == "" {
			return nil, fmt.Errorf("%w: create needs name", ErrInvalidInput)
		}
		if find(def.Name) != nil {
			return nil, fmt.Errorf("%w: an organization named %q already exists", ErrInvalidInput, def.Name)
		}
		return &networkPlan{target: "create organization " + def.Name, action: "create_organization", after: def, reversible: true, undo: "disable it (action disable); deleting needs confirm",
			do: func(ctx context.Context) error {
				_, _, err := s.API().Organizations.Create(ctx, ports.OrganizationCreateRequest{Name: def.Name, Type: def.Type, OnPrem: def.OnPrem})
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				os, _, err := s.API().Organizations.List(ctx)
				for _, o := range os {
					if o.Name == def.Name {
						return true, nil, err
					}
				}
				return false, len(os), err
			}}, nil
	}
	cur := find(in.Name)
	if cur == nil {
		return nil, nil
	}
	id := string(cur.ID)
	before, _ := model.Generic(cur)
	switch in.Action {
	case "rename":
		var def struct {
			Name string `json:"name"`
		}
		if err := decodeDefinition(in.Definition, &def, "name"); err != nil {
			return nil, err
		}
		if strings.TrimSpace(def.Name) == "" {
			return nil, fmt.Errorf("%w: rename needs the new name", ErrInvalidInput)
		}
		return &networkPlan{target: "rename organization " + cur.Name, action: "rename_organization", before: before, after: def, reversible: true, undo: "rename it back",
			do: func(ctx context.Context) error {
				_, err := s.API().Organizations.Update(ctx, id, def.Name)
				return err
			},
			verify: state(id, func(o domain.Organization) bool { return o.Name == def.Name })}, nil
	case "enable", "disable":
		off := in.Action == "disable"
		p := &networkPlan{target: in.Action + " organization " + cur.Name, action: in.Action + "_organization", before: before, reversible: true,
			undo:   "run the opposite action",
			limits: []string{"a disabled organization's users cannot sign in; nothing is deleted"},
			do: func(ctx context.Context) error {
				_, err := s.API().Organizations.SetEnabled(ctx, id, !off)
				return err
			},
			verify: state(id, func(o domain.Organization) bool { return o.Disabled == off })}
		if off {
			p.confirm = cur.Name
		}
		return p, nil
	case "delete":
		return &networkPlan{target: "delete organization " + cur.Name, action: "delete_organization", before: before, reversible: false, confirm: cur.Name,
			undo:   "none: the organization, its networks, snapshots and users are removed",
			limits: []string{"read the organization's networks first; this cannot be recovered through these skills"},
			do:     func(ctx context.Context) error { return s.DeleteOrganization(ctx, id) },
			verify: func(ctx context.Context) (bool, any, error) {
				os, _, err := s.API().Organizations.List(ctx)
				for _, o := range os {
					if string(o.ID) == id {
						return false, nil, err
					}
				}
				return true, nil, err
			}}, nil
	}
	return nil, fmt.Errorf("%w: organizations take action create, rename, enable, disable or delete", ErrInvalidInput)
}

// planCVEIndex replaces the vulnerability (CVE) index with a gzip file the caller has (for an installation that cannot reach the vendor feed), or goes back to the index bundled with
// Forward. Forward accepts the change and applies it in the background, so the read-back is not waited for.
func planCVEIndex(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	cur, _, err := s.API().CVEIndex.Metadata(ctx)
	if err != nil {
		return nil, err
	}
	before, _ := model.Generic(cur)
	switch in.Action {
	case "upload":
		var def struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		}
		if err := decodeDefinition(in.Definition, &def, "path (a .gz file), sha256 (optional, checked against the file)"); err != nil {
			return nil, err
		}
		if def.Path == "" {
			return nil, fmt.Errorf("%w: upload needs definition.path, a gzip file of the index", ErrInvalidInput)
		}
		st, serr := s.Host().Stat(def.Path)
		if serr != nil || st.IsDir() {
			return nil, fmt.Errorf("%w: definition.path %s is not a readable file", ErrInvalidInput, def.Path)
		}
		return &networkPlan{target: "replace the CVE index with " + def.Path, action: "upload_cve_index", before: before, after: map[string]any{"path": def.Path, "bytes": st.Size()}, reversible: true,
			undo:   "delete the uploaded index (action delete) to use the bundled one again",
			limits: []string{"Forward accepts the upload and processes it in the background: read inspect-platform area cve_index for the new digest; this skill does not wait", "the file is read on apply, not in the dry run"},
			do: func(ctx context.Context) error {
				b, err := s.Host().ReadFile(def.Path)
				if err != nil {
					return fmt.Errorf("%w: %v", ErrInvalidInput, err)
				}
				_, err = s.API().CVEIndex.Put(ctx, &domain.CVEIndexDownload{Gzip: b, SHA256: def.SHA256})
				return err
			}}, nil
	case "delete":
		if cur.Bundled() {
			return nil, nil
		}
		return &networkPlan{target: "delete the uploaded CVE index and use the bundled one", action: "delete_cve_index", before: before, reversible: false, confirm: "cve_index",
			undo:   "none: upload the file again",
			limits: []string{"applied in the background; read inspect-platform area cve_index to see the bundled digest"}, do: func(ctx context.Context) error { _, err := s.API().CVEIndex.Delete(ctx); return err }}, nil
	}
	return nil, fmt.Errorf("%w: cve_index takes action upload or delete", ErrInvalidInput)
}

// planInfobloxChange updates or deletes an Infoblox instance by its numeric id (definition.id for the instance; name stays "infoblox"). Its address cannot be edited; a new password is
// optional and comes from the secret.
func planInfobloxChange(ctx context.Context, s session.Session, in editPlatformInput, needSecret func() (string, error)) (*networkPlan, error) {
	var def struct {
		ID       string  `json:"id"`
		Name     *string `json:"name"`
		Username *string `json:"username"`
	}
	if err := decodeDefinition(in.Definition, &def, "id (the instance id, from inspect-platform area integrations), name, username (the password comes from secret_file or secret_env)"); err != nil {
		return nil, err
	}
	if def.ID == "" || (in.Action != "update" && in.Action != "delete") {
		return nil, fmt.Errorf("%w: infoblox takes action create, update or delete; update and delete need definition.id", ErrInvalidInput)
	}
	list, _, err := s.API().Integrations.ListInfoblox(ctx)
	if err != nil {
		return nil, err
	}
	var cur *domain.InfobloxInstance
	for i := range list {
		if string(list[i].ID) == def.ID {
			cur = &list[i]
		}
	}
	if cur == nil {
		return nil, nil
	}
	before, _ := model.Generic(cur)
	gone := func(ctx context.Context) (bool, any, error) {
		l, _, e := s.API().Integrations.ListInfoblox(ctx)
		for _, x := range l {
			if string(x.ID) == def.ID {
				return false, x, e
			}
		}
		return true, nil, e
	}
	if in.Action == "delete" {
		if in.SecretFile != "" || in.SecretEnv != "" || def.Name != nil || def.Username != nil {
			return nil, fmt.Errorf("%w: delete takes definition.id only", ErrInvalidInput)
		}
		return &networkPlan{target: "delete Infoblox instance " + cur.Name, action: "delete_infoblox", before: before, reversible: false, confirm: def.ID,
			undo: "none: create it again (the password must be re-entered)",
			do: func(ctx context.Context) error {
				_, err := s.API().Integrations.DeleteInfoblox(ctx, def.ID)
				return err
			}, verify: gone}, nil
	}
	withSecret := in.SecretFile != "" || in.SecretEnv != ""
	if def.Name == nil && def.Username == nil && !withSecret {
		return nil, fmt.Errorf("%w: update must change name, username or the password (secret_file or secret_env)", ErrInvalidInput)
	}
	after := map[string]any{"fields": def}
	if withSecret {
		after["password"] = model.SecretFromString("x")
	}
	return &networkPlan{target: "update Infoblox instance " + cur.Name, action: "update_infoblox", before: before, after: after, reversible: true,
		undo:   "update again with the before values; the password is never read back",
		limits: []string{"the instance's address cannot be edited"},
		do: func(ctx context.Context) error {
			patch := domain.InfobloxInstanceUpdate{Name: def.Name, Username: def.Username}
			if withSecret {
				pw, err := needSecret()
				if err != nil {
					return err
				}
				patch.Password = &pw
			}
			_, err := s.API().Integrations.UpdateInfoblox(ctx, def.ID, patch)
			return err
		},
		verify: func(ctx context.Context) (bool, any, error) {
			l, _, e := s.API().Integrations.ListInfoblox(ctx)
			for _, x := range l {
				if string(x.ID) == def.ID {
					g, _ := model.Generic(x)
					return (def.Name == nil || x.Name == *def.Name) && (def.Username == nil || x.Username == *def.Username), g, e
				}
			}
			return false, nil, e
		}}, nil
}

// needSecretFor reads the one secret of an edit-platform action (a password), trimmed.
func needSecretFor(s session.Session, in editPlatformInput) (string, error) {
	sec, err := s.ReadSecret(in.SecretFile, in.SecretEnv)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return strings.TrimSpace(sec.Reveal()), nil
}
