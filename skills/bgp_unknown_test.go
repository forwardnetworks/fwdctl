package skills_test

import (
	"cmp"
	"net/http"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/result"
)

// A neighbor's advertised_prefixes comes from the device's own session counter. Seen in the field (G30): the counter said 0 for sessions
// whose Adj-RIB-Out held prefixes, and a 0 read as "advertises nothing". The row must say the two disagree, and a 0 that cannot be checked
// must not stand as proof.
func TestBGPNeighborsZeroCounterIsNeverReadAsNothingAdvertised(t *testing.T) {
	routes := modelRoutes()
	base := routes[nqePath]
	routes[nqePath] = func(r *http.Request, body []byte) (int, any) {
		code, v := base(r, body)
		if strings.Contains(string(body), "protocol.bgp") {
			for _, row := range v.(map[string]any)["items"].([]map[string]any) {
				row["advertised"] = 0 // both sessions: the ISP one has 478 distinct prefixes in its Adj-RIB-Out, the core one 5
			}
		}
		return code, v
	}
	r, _ := mustRun(t, "inspect-bgp-neighbors", routes, `{"network_id":"n1"}`)
	text := modelEv(t, r)
	if r.Status != result.OK {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	if strings.Count(text, `"advertised_prefixes_disagrees"`) != 2 || !strings.Contains(text, "holds 478 distinct prefixes") {
		t.Errorf("each row whose counter is 0 but whose Adj-RIB-Out holds prefixes says so: %s", text)
	}
	if !strings.Contains(strings.Join(r.Limits, "\n"), "2 neighbor(s) show advertised_prefixes 0 while their Adj-RIB-Out holds prefixes") {
		t.Errorf("limits: %q", r.Limits)
	}

	// without the Adj-RIB-Out there is nothing to check a 0 against: say so
	r, _ = mustRun(t, "inspect-bgp-neighbors", routes, `{"network_id":"n1","skip_adj_rib_out":true}`)
	if !strings.Contains(strings.Join(r.Limits, "\n"), "2 neighbor(s) show advertised_prefixes 0 with no Adj-RIB-Out to check it against") {
		t.Errorf("an unchecked 0 must be named: %q", r.Limits)
	}
	if strings.Contains(modelEv(t, r), "advertised_prefixes_disagrees") {
		t.Errorf("no disagreement can be claimed without the Adj-RIB-Out")
	}

	// a non-zero counter carries no such note
	r, _ = mustRun(t, "inspect-bgp-neighbors", modelRoutes(), `{"network_id":"n1"}`)
	if strings.Contains(modelEv(t, r), "advertised_prefixes_disagrees") || strings.Contains(strings.Join(r.Limits, "\n"), "show advertised_prefixes 0") {
		t.Errorf("counters 477 and 5 need no note: %q", r.Limits)
	}
}

// When the advertised view finds no prefixes, it says why (G31): an Adj-RIB-Out that was never collected means "not known", one that was
// collected and is empty means "sends nothing". The two must not read alike.
func TestBGPAdvertisedSaysWhyThereAreNoPrefixes(t *testing.T) {
	type state struct {
		device, rib, neighbor, collected bool
	}
	run := func(st state) result.Result {
		routes := map[string]fwdtest.Handler{
			snapsPath: ready("s1"),
			nqePath: func(_ *http.Request, body []byte) (int, any) {
				q := string(body)
				rows := func(r []map[string]any) (int, any) { return 200, map[string]any{"items": r, "totalNumItems": len(r)} }
				switch {
				case strings.Contains(q, "select {os:"):
					if !st.device {
						return rows(nil)
					}
					return rows([]map[string]any{{"os": "EOS", "rib": st.rib}})
				case strings.Contains(q, "present: isPresent(n."):
					if !st.neighbor {
						return rows(nil)
					}
					return rows([]map[string]any{{"afi": "IPV4_UNICAST", "present": st.collected}})
				case strings.Contains(q, "foreach route in"):
					return rows(nil) // the RIB read itself: no prefixes in every case
				case strings.Contains(q, "select {session:"):
					return rows([]map[string]any{{"session": "INET", "peer": "203.0.113.1"}})
				}
				return 400, map[string]any{"message": "unexpected query: " + q}
			},
		}
		r, _ := mustRun(t, "inspect-bgp-neighbors", routes, `{"network_id":"n1","device":"wan1","peer":"203.0.113.1","vrf":"INET","advertised":{}}`)
		return r
	}

	cases := []struct {
		name   string
		st     state
		status result.Status
		want   string
	}{
		{"no such device", state{}, result.Unknown, `no device named "wan1"`},
		{"no BGP RIB", state{device: true}, result.Unknown, "holds no BGP RIB for wan1 (EOS)"},
		{"peer not in the RIB", state{device: true, rib: true}, result.Unknown, "has no entry for peer 203.0.113.1"},
		{"not collected", state{device: true, rib: true, neighbor: true}, result.Unknown, "was not collected"},
		{"collected and empty", state{device: true, rib: true, neighbor: true, collected: true}, result.OK, "wan1 advertises 0 IPv4 prefixes to 203.0.113.1"},
	}
	for _, c := range cases {
		r := run(c.st)
		if r.Status != c.status || !strings.Contains(r.Finding, c.want) {
			t.Errorf("%s: %s %q, want %s containing %q", c.name, r.Status, r.Finding, c.status, c.want)
		}
		if c.status == result.Unknown && !strings.Contains(r.Finding, "No IPv4 prefixes found in Adj-RIB-Out") {
			t.Errorf("%s: the unknown keeps its first words: %q", c.name, r.Finding)
		}
	}
	if r := run(cases[3].st); !strings.Contains(strings.Join(r.NextActions, ","), "inspect-device-files") {
		t.Errorf("not collected points at the device files: %q", r.NextActions)
	}
	if r := run(cases[4].st); strings.Contains(strings.Join(r.Limits, "\n"), "not proof") {
		t.Errorf("a collected, empty RIB is not hedged as unproven: %q", r.Limits)
	}
}

// "Collected and empty" is an answer only for a VRF that holds the session, with nothing cut and no IPv4 route to the peer anywhere else: the RIB is kept
// per device and peer, so a wrong or missing vrf looks just like an empty one. Review findings on the first version of the test above.
func TestBGPAdvertisedIsNeverZeroWhenTheRoutesMayBeElsewhere(t *testing.T) {
	const peer = "203.0.113.1"
	type row = map[string]any
	route := func(afi, vrf, prefix string) row {
		return row{"peer": peer, "afi": afi, "vrf": vrf, "prefix": prefix, "active": true}
	}
	session := func(vrf, peer string) row { return row{"session": vrf, "peer": peer} }
	plain := []row{{"afi": "IPV4_UNICAST", "present": true}}
	cases := []struct {
		name, input, direction string
		noRIB                  bool
		families, routes, sess []row
		sessFails, cut         bool
		status                 result.Status
		want, never            []string
	}{
		{name: "the routes are in VRF INET and vrf is omitted", families: []row{{"afi": "IPV4_UNICAST", "present": true}}, routes: []row{route("IPV4_UNICAST", "INET", "192.0.2.0/24")}, sess: []row{session("INET", peer)},
			status: result.Unknown, want: []string{"VRF default", "IPV4_UNICAST in VRF INET"}},
		{name: "the vrf does not exist", input: `"vrf":"INTE",`, families: []row{{"afi": "IPV4_UNICAST", "present": true}}, routes: []row{route("IPV4_UNICAST", "INET", "192.0.2.0/24")}, sess: []row{session("INET", peer)},
			status: result.Unknown, want: []string{"VRF INTE", "VRF INET"}},
		{name: "no routes at all, and the session is in another VRF", families: []row{{"afi": "IPV4_UNICAST", "present": true}}, sess: []row{session("INET", peer), session("default", "203.0.113.9")},
			status: result.Unknown, want: []string{"VRF default holds no session", "INET"}},
		{name: "no VRF holds the session", families: []row{{"afi": "IPV4_UNICAST", "present": true}}, sess: []row{session("default", "203.0.113.9")},
			status: result.Unknown, want: []string{"no VRF of this device holds a session"}},
		{name: "the sessions cannot be read", families: []row{{"afi": "IPV4_UNICAST", "present": true}}, sessFails: true, status: result.Unknown, want: []string{"is not known"}},
		{name: "only VPN routes were collected", families: []row{{"afi": "L3VPN_IPV4_UNICAST", "present": true}}, sess: []row{session("default", peer)}, status: result.Unknown, want: []string{"was not collected"}},
		{name: "VPN routes beside an empty plain family", families: []row{{"afi": "IPV4_UNICAST", "present": true}, {"afi": "L3VPN_IPV4_UNICAST", "present": true}}, routes: []row{route("L3VPN_IPV4_UNICAST", "INET", "192.0.2.0/24")}, sess: []row{session("default", peer)},
			status: result.Unknown, want: []string{"L3VPN_IPV4_UNICAST in VRF INET"}},
		{name: "Juniper's IPV4_ANY, collected and empty", families: []row{{"afi": "IPV4_ANY", "present": true}}, sess: []row{session("default", peer)}, status: result.OK, want: []string{"advertises 0 IPv4 prefixes", "VRF default"}},
		{name: "Juniper's IPV4_ANY with a route", families: []row{{"afi": "IPV4_ANY", "present": true}}, routes: []row{route("IPV4_ANY", "", "192.0.2.0/24")}, sess: []row{session("default", peer)}, status: result.OK, want: []string{"advertises 1 distinct IPv4 prefixes"}},
		{name: "only IPv6 routes: IPv4 is empty", input: `"vrf":"INET",`, families: []row{{"afi": "IPV4_UNICAST", "present": true}}, routes: []row{route("IPV6_UNICAST", "INET", "2001:db8::/32")}, sess: []row{session("INET", peer)},
			status: result.OK, want: []string{"advertises 0 IPv4 prefixes", "VRF INET"}},
		{name: "the route read was cut", families: plain, routes: []row{route("IPV6_UNICAST", "INET", "2001:db8::/32")}, cut: true, sess: []row{session("default", peer)}, status: result.Unknown, want: []string{"was cut at"}},
		{name: "a prefix that cannot be read", families: plain, routes: []row{route("IPV4_UNICAST", "", "not a prefix")}, sess: []row{session("default", peer)}, status: result.Unknown, want: []string{"1 IPv4 route", "could not be read"}},
		// the received list holds what is left after input policy, and this call never reads what the device sends
		{name: "received, collected and empty", direction: "in", families: plain, sess: []row{session("default", peer)}, status: result.OK,
			want: []string{"accepted 0 IPv4 prefixes from " + peer, "after input policy", "denied are not listed", "may have sent"}, never: []string{"received 0", "sends this peer", "advertise"}},
		{name: "received, not collected", direction: "in", families: []row{{"afi": "IPV4_UNICAST", "present": false}}, sess: []row{session("default", peer)}, status: result.Unknown,
			want: []string{"was not collected", "collectBgpAdvertisements", "what the peer sent is unknown"}, never: []string{"advertised-routes", "what it sends"}},
		{name: "received, no BGP RIB", direction: "in", noRIB: true, status: result.Unknown, want: []string{"holds no BGP RIB", "what the peer sent"}, never: []string{"what it sends"}},
	}
	for _, c := range cases {
		routes := map[string]fwdtest.Handler{snapsPath: ready("s1"), nqePath: func(_ *http.Request, body []byte) (int, any) {
			q := string(body)
			rows := func(r []row) (int, any) { return 200, map[string]any{"items": r, "totalNumItems": len(r)} }
			switch {
			case strings.Contains(q, "select {os:"):
				return rows([]row{{"os": "JUNOS", "rib": !c.noRIB}})
			case strings.Contains(q, "present: isPresent(n."):
				return rows(c.families)
			case strings.Contains(q, "foreach route in"):
				if c.cut { // more rows than the read takes: every page is full
					page := make([]row, 10000)
					for i := range page {
						page[i] = c.routes[0]
					}
					return 200, map[string]any{"items": page, "totalNumItems": 10000000}
				}
				return rows(c.routes)
			case strings.Contains(q, "select {session:"):
				if c.sessFails {
					return 500, map[string]any{"message": "no"}
				}
				return rows(c.sess)
			}
			return 400, map[string]any{"message": "unexpected query: " + q}
		}}
		r, _ := mustRun(t, "inspect-bgp-neighbors", routes, `{"network_id":"n1","device":"wan1","peer":"`+peer+`",`+c.input+`"advertised":{"direction":"`+cmp.Or(c.direction, "out")+`"}}`)
		if r.Status != c.status {
			t.Errorf("%s: %s %q, want %s", c.name, r.Status, r.Finding, c.status)
		}
		for _, w := range c.want {
			if !strings.Contains(r.Finding, w) {
				t.Errorf("%s: the finding lacks %q: %q", c.name, w, r.Finding)
			}
		}
		for _, w := range c.never {
			if strings.Contains(r.Finding, w) {
				t.Errorf("%s: the finding must not say %q: %q", c.name, w, r.Finding)
			}
		}
	}
}

// The neighbor rows count the same families as the advertised list: Juniper's IPV4_ANY is plain IPv4, and VPN routes are not.
func TestBGPNeighborsCountPlainIPv4Only(t *testing.T) {
	for afi, want := range map[string]bool{"IPV4_ANY": true, "IPV4_UNICAST": true, "L3VPN_IPV4_UNICAST": false} {
		routes := modelRoutes()
		base := routes[nqePath]
		routes[nqePath] = func(r *http.Request, body []byte) (int, any) {
			code, v := base(r, body)
			if rows, ok := v.(map[string]any)["items"].([]map[string]any); ok && code == 200 {
				for _, row := range rows {
					if strings.Contains(string(body), "protocol.bgp") {
						row["advertised"] = 0
					} else if row["afi"] == "IPV4_UNICAST" {
						row["afi"] = afi
					}
				}
			}
			return code, v
		}
		r, _ := mustRun(t, "inspect-bgp-neighbors", routes, `{"network_id":"n1"}`)
		if got := strings.Contains(modelEv(t, r), `"advertised_prefixes_disagrees"`); got != want {
			t.Errorf("%s: counted as plain IPv4 = %v, want %v", afi, got, want)
		}
	}
}
