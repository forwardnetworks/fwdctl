package skills

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// expiryLimit says what expires_at is and how far to trust it.
const expiryLimit = "Forward reports each such network expires at its expires_at; expires_at is this host's clock when the network list arrived plus seconds_to_expiry, so it is accurate only to the clock difference with Forward"

// expiresAt is the read time plus Forward's seconds to expiry, in RFC 3339 UTC to the second; ok is false when Forward gave none.
func expiresAt(n domain.Network, readAt time.Time) (string, bool) {
	if n.SecondsToExpiry == nil {
		return "", false
	}
	return readAt.UTC().Truncate(time.Second).Add(time.Duration(*n.SecondsToExpiry) * time.Second).Format(time.RFC3339), true
}

// createdByLogin is the one rule for "this login made it", used by view mine and by edit-workspace's delete: a non-empty creator equal to
// the login's non-empty username or non-empty email, ignoring case. An empty value never matches.
func createdByLogin(creator string, u domain.User) bool {
	if creator == "" {
		return false
	}
	return (u.Username != "" && strings.EqualFold(creator, u.Username)) || (u.Email != "" && strings.EqualFold(creator, u.Email))
}

// matchedAgainst says which of the login's names creators were compared with, never their values.
func matchedAgainst(u domain.User) string {
	const tail = " as Forward's login read returned them for this login (for an API token, whichever user Forward names there)"
	switch {
	case u.Username != "" && u.Email != "":
		return "creators were matched against this login's username and email," + tail
	case u.Username != "":
		return "creators were matched against this login's username only: this login has no email;" + tail
	default:
		return "creators were matched against this login's email only: this login has no username;" + tail
	}
}

// createdTime parses a network's created time; ok is false when it is missing or does not parse.
func createdTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// listMine is view mine: the networks this login created, newest first, each with its kind, expiry and the dry-run delete to run.
// It reads only (the network list and the login); every delete it names is the target skill's dry run until that skill is applied.
func listMine(ctx context.Context, s session.Session, in networksInput, cx result.Context) (result.Result, error) {
	nets, err := s.Networks(ctx)
	if err != nil {
		return result.Result{}, err
	}
	readAt := time.Now()
	me, merr := currentSession(ctx, s)
	if merr != nil {
		return result.NewUnknown(networksName, "Which networks this login created is unknown: the login could not be read", cx,
			[]string{"the login could not be read (" + merr.Error() + "); nothing is listed, which is not 'none'"}, result.Options{})
	}
	if me.User.Username == "" && me.User.Email == "" {
		return result.NewUnknown(networksName, "Which networks this login created is unknown: the login has no username or email to match creators against", cx,
			[]string{"the login was read, but it has no username or email to match creators against; nothing is listed, which is not 'none'"}, result.Options{})
	}
	if len(nets) == 0 {
		return result.NewUnknown(networksName, "No networks were returned", cx,
			[]string{"this login can see no networks; that is a permissions gap or an empty account, and this skill cannot tell which"}, result.Options{})
	}
	// every visible network's workspaces, before the name filter: a parent's note must not depend on the page or the filter
	children := map[string][]domain.Network{}
	for _, n := range nets {
		if p := string(n.ParentID); p != "" {
			children[p] = append(children[p], n)
		}
	}
	want := strings.ToLower(strings.TrimSpace(in.Name))
	var mine []domain.Network
	matched, creatorless := 0, 0
	for _, n := range nets {
		if want != "" && !strings.Contains(strings.ToLower(n.Name), want) && string(n.ID) != want {
			continue
		}
		matched++
		if n.Creator == "" {
			creatorless++
			continue
		}
		if createdByLogin(n.Creator, me.User) {
			mine = append(mine, n)
		}
	}
	if matched == 0 {
		return result.NewUnknown(networksName, "No networks were returned", cx,
			[]string{fmt.Sprintf("none of the %d visible network(s) matches %q; that is a wrong name or a permissions gap, and this skill cannot tell which", len(nets), in.Name)}, result.Options{})
	}
	var limits []string
	if creatorless > 0 {
		limits = append(limits, fmt.Sprintf("%d network(s) record no creator, so whether this login made them is unknown; they are not listed", creatorless))
	}
	if matched == creatorless {
		return result.NewUnknown(networksName, fmt.Sprintf("Which of these networks this login created is unknown: all %d record no creator", creatorless), cx, limits, result.Options{})
	}
	sort.SliceStable(mine, func(i, j int) bool {
		ti, oi := createdTime(mine[i].CreatedAt)
		tj, oj := createdTime(mine[j].CreatedAt)
		switch {
		case oi && oj && !ti.Equal(tj):
			return ti.After(tj)
		case oi != oj:
			return oi
		}
		return mine[i].Name < mine[j].Name
	})
	rows := make([]map[string]any, 0, len(mine))
	dated, never, unknown, plain := 0, 0, 0, 0
	for _, n := range mine {
		id, ws := string(n.ID), string(n.ParentID) != ""
		row := map[string]any{"id": id, "name": n.Name, "kind": "network"}
		if ws {
			row["kind"], row["parent_id"] = "workspace", string(n.ParentID)
		} else {
			plain++
		}
		if n.CreatedAt != "" {
			row["created_at"] = n.CreatedAt
		}
		if n.RetentionDays != nil {
			row["retention_days"] = *n.RetentionDays
		}
		if at, ok := expiresAt(n, readAt); ok {
			row["seconds_to_expiry"], row["expires_at"], row["expiry"] = *n.SecondsToExpiry, at, "date"
			dated++
		} else if ws {
			row["expiry"] = "unknown"
			unknown++
		} else {
			row["expiry"] = "never"
			never++
		}
		if ws {
			row["delete"] = map[string]any{"skill": "edit-workspace", "input": map[string]any{"network_id": id, "delete_workspace": true, "confirm_name": n.Name}}
		} else {
			row["delete"] = map[string]any{"skill": "edit-network", "input": map[string]any{"object": "network", "action": "delete", "network_id": id, "confirm": id}}
		}
		if kids := children[id]; len(kids) > 0 {
			list := make([]map[string]any, 0, len(kids))
			for _, k := range kids {
				list = append(list, map[string]any{"id": string(k.ID), "name": k.Name, "created_by_this_login": createdByLogin(k.Creator, me.User)})
			}
			row["workspaces"] = list
			row["delete_first"] = "delete these workspaces first: Forward may refuse to delete a network that is a workspace's parent; only this login's own workspaces can be deleted with edit-workspace"
		}
		rows = append(rows, row)
	}
	total := len(rows)
	limits = append(limits, "listed: the networks whose recorded creator is this login's username or email, ignoring case",
		"nothing here deletes anything: run each delete as given to read its plan (a dry run), then run it again with apply: true",
		"a network deleted moments ago may still be listed: Forward may delete in the background")
	if total == 0 {
		limits = append(limits, matchedAgainst(me.User))
		return result.Build(networksName, result.OK, fmt.Sprintf("This login created none of the %d network(s) that record a creator; %d record no creator", matched-creatorless, creatorless),
			result.Deterministic, cx, result.Options{Limits: limits,
				Evidence: []result.Evidence{result.NewEvidence(result.EvState, "listNetworks", nil, map[string]any{"total": 0, "networks": []map[string]any{}}, "0 networks")}})
	}
	if dated > 0 {
		limits = append(limits, expiryLimit)
	}
	if never > 0 {
		limits = append(limits, fmt.Sprintf("Forward reports no expiry for %d network(s) without a parent: each stays until deleted", never))
	}
	if unknown > 0 {
		limits = append(limits, fmt.Sprintf("%d workspace(s) carry no expiry from Forward: their expiry is unknown", unknown))
	}
	if plain > 0 {
		limits = append(limits, "a parent may also have workspaces this login cannot see; Forward may refuse to delete it for that reason")
	}
	if in.Offset >= total {
		return result.NewUnknown(networksName, fmt.Sprintf("Offset %d is beyond the %d networks", in.Offset, total), cx,
			[]string{fmt.Sprintf("offset %d is past the end of the %d networks", in.Offset, total)}, result.Options{})
	}
	end := min(in.Offset+in.Limit, total)
	var omitted []result.Omission
	finding := fmt.Sprintf("Of the %d matching network(s), this login created %d: %d with an expiry date, %d that never expire, %d with an unknown expiry", matched, total, dated, never, unknown)
	if in.Offset > 0 || end < total {
		omitted = append(omitted, result.Omission{What: "networks", Total: total, Shown: end - in.Offset, From: in.Offset, Paged: true, Next: pageNext(end, total)})
		finding += fmt.Sprintf(". This is a page, not the whole list: %d of %d shown, next offset=%d", end-in.Offset, total, end)
	}
	detail := map[string]any{"total": total, "offset": in.Offset, "returned": end - in.Offset, "networks": rows[in.Offset:end]}
	return result.Build(networksName, result.OK, finding, result.Deterministic, cx,
		result.Options{Limits: limits, Omitted: omitted, NextActions: []string{"edit-workspace", "edit-network"},
			Evidence: []result.Evidence{result.NewEvidence(result.EvState, "listNetworks", nil, detail, fmt.Sprintf("%d networks", total))}})
}
