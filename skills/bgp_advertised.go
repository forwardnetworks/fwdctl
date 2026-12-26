package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// advertisedInput is inspect-bgp-neighbors' advertised option: list the prefixes one device sends to one peer, optionally only those outside some blocks.
type advertisedInput struct {
	// Outside keeps only prefixes that do not lie inside any of these CIDR blocks (a prefix wider than a block, or overlapping it, is outside).
	Outside []string `json:"outside"`
	// Direction is "out" (the default: what the device advertises to the peer) or "in" (what it received from the peer, Adj-RIB-In after input policy: every distinct prefix, to pick one to withdraw).
	Direction string `json:"direction"`
}

const (
	defaultAdvertisedRows = 100
	maxAdvertisedRows     = 1000
	maxAdvertisedRead     = 200000
)

// advertisedQuery reads one device's Adj-RIB-Out after output policy, one row per route; the peer and address family are filtered here, not in the query, so the peer
// address needs no quoting in NQE. The device name is a string literal, checked by the caller.
func advertisedQuery(device, peer string, received bool) string {
	rib := "adjRibOutPost"
	if received {
		rib = "adjRibInPost"
	}
	return `foreach device in network.devices
where device.name == "` + device + `"
where isPresent(device.bgpRib)
foreach afi in device.bgpRib.afiSafis
foreach n in afi.neighbors
where n.neighborAddress == ipAddress("` + peer + `")
where isPresent(n.` + rib + `)
foreach route in n.` + rib + `.routes
foreach attr in route.pathAttributes
select {peer: n.neighborAddress, afi: afi.afiSafiName, vrf: route.vrf, prefix: route.prefix, nextHop: attr.nextHop, origin: attr.origin, localPref: attr.localPref, asPath: attr.asPath?.members, active: attr.activeRoute}`
}

// bgpAdvertised is inspect-bgp-neighbors with advertised: the prefixes a device advertises to one BGP peer after output policy, for IPv4 unicast in one VRF, as the minimal set
// (a prefix inside another advertised prefix is dropped), paged, with an optional filter to those outside given blocks and a count by containing /16. It is the list behind the
// counts the neighbor rows give, for exclude-set and connection design.
func bgpAdvertised(ctx context.Context, s session.Session, in inspectBGPNeighborsInput, adv advertisedInput, sid string, cx result.Context) (result.Result, error) {
	if in.Device == "" || in.Peer == "" {
		return result.Result{}, fmt.Errorf("%w: advertised needs device and peer (the peer address); add vrf for a non-default VRF", ErrInvalidInput)
	}
	if strings.ContainsAny(in.Device, "\"\\\n") {
		return result.Result{}, fmt.Errorf("%w: device names with a quote or backslash are not supported here", ErrInvalidInput)
	}
	peer, err := netip.ParseAddr(strings.TrimSpace(in.Peer))
	if err != nil {
		return result.Result{}, fmt.Errorf("%w: peer must be an IP address", ErrInvalidInput)
	}
	received := false
	switch strings.ToLower(strings.TrimSpace(adv.Direction)) {
	case "", "out":
	case "in":
		received = true
		if len(adv.Outside) > 0 {
			return result.Result{}, fmt.Errorf("%w: outside filters what the device advertises (direction out); it does not apply to direction in", ErrInvalidInput)
		}
	default:
		return result.Result{}, fmt.Errorf("%w: advertised.direction is out (what the device advertises, the default) or in (what it received)", ErrInvalidInput)
	}
	if in.Unmodelled || in.State != "" || in.PeerAS != 0 || in.Offset < 0 {
		return result.Result{}, fmt.Errorf("%w: with advertised, only device, peer, vrf, limit, offset and snapshot_id apply", ErrInvalidInput)
	}
	var outside []netip.Prefix
	for _, c := range adv.Outside {
		p, perr := netip.ParsePrefix(strings.TrimSpace(c))
		if perr != nil {
			return result.Result{}, fmt.Errorf("%w: outside entry %q is not a CIDR block", ErrInvalidInput, c)
		}
		outside = append(outside, p.Masked())
	}
	wantVRF := in.VRF
	if wantVRF == "" || strings.EqualFold(wantVRF, "default") {
		wantVRF = ""
	}
	sameVRF := func(v string) bool { // the default VRF is null or empty on some rows and the name "default" on others
		if wantVRF == "" {
			return v == "" || strings.EqualFold(v, "default")
		}
		return v == wantVRF
	}
	ribName := "Adj-RIB-Out"
	if received {
		ribName = "Adj-RIB-In"
	}
	sawForPeer := map[string]bool{}
	rows, _, trunc, err := s.RunNQEAll(ctx, in.NetworkID, sid, advertisedQuery(in.Device, peer.String(), received), maxAdvertisedRead)
	if err != nil {
		return result.Result{}, err
	}
	type attrs struct {
		nextHop, origin string
		localPref       any
		asPath          []string
		active          bool
	}
	var seen = map[netip.Prefix]bool{}
	info := map[netip.Prefix]attrs{}
	var other, unreadable int
	elsewhere := map[string]bool{} // where IPv4 routes to this peer were found that are not in the list asked for
	for _, r := range rows {
		rp, perr := netip.ParseAddr(strings.TrimSpace(str(r["peer"])))
		if perr != nil || rp != peer {
			continue
		}
		sawForPeer[str(r["afi"])+" in VRF "+firstNonEmpty(str(r["vrf"]), "(default)")] = true
		if !ipv4UnicastFamily(str(r["afi"])) || !sameVRF(str(r["vrf"])) {
			other++
			if strings.Contains(strings.ToUpper(str(r["afi"])), "IPV4") {
				elsewhere[str(r["afi"])+" in VRF "+firstNonEmpty(str(r["vrf"]), "(default)")] = true
			}
			continue
		}
		p, perr := netip.ParsePrefix(strings.TrimSpace(str(r["prefix"])))
		if perr != nil {
			unreadable++
			continue
		}
		mp := p.Masked()
		seen[mp] = true
		a := attrs{nextHop: strings.TrimSpace(str(r["nextHop"])), origin: str(r["origin"]), localPref: r["localPref"]}
		if l, ok := r["asPath"].([]any); ok {
			for _, m := range l {
				if f, ok := m.(float64); ok { // AS numbers can exceed 2^31: print them whole, not as 4.25e+09
					a.asPath = append(a.asPath, strconv.FormatFloat(f, 'f', -1, 64))
					continue
				}
				a.asPath = append(a.asPath, fmt.Sprint(m))
			}
		}
		a.active, _ = r["active"].(bool)
		// several paths for one prefix (multipath): keep the active one, else the first seen
		if cur, ok := info[mp]; !ok || (a.active && !cur.active) {
			info[mp] = a
		}
	}
	if len(seen) == 0 {
		lim := []string{fmt.Sprintf("%d row(s) of this device's %s for peer %s were read; none is an IPv4 unicast route in VRF %q", len(rows), ribName, peer, firstNonEmpty(in.VRF, "default")),
			ribName + " is only reported by some platforms (Junos, IOS, IOS-XE, NX-OS and IOS-XR for Adj-RIB-Out) and, for Adj-RIB-In, only where received BGP advertisements are collected on the device; no rows means the device, the peer address or the VRF is not as given, or the platform or collection does not provide it: that is not proof the peer sends or sent nothing (inspect-bgp-neighbors without advertised lists the device's peers and VRFs)"}
		if len(sawForPeer) > 0 {
			seen := make([]string, 0, len(sawForPeer))
			for k := range sawForPeer {
				seen = append(seen, k)
			}
			sort.Strings(seen)
			lim = append(lim, "rows for this peer were found in: "+strings.Join(seen, "; "))
		}
		if other > 0 {
			lim = append(lim, fmt.Sprintf("%d route(s) go to this peer in other VRFs or families", other))
		}
		why, next, empty := advertisedWhyNone(ctx, s, in.NetworkID, sid, in.Device, peer, received, ribName)
		if empty {
			// the RIB is kept per device and peer, not per VRF: "collected and empty" is an answer for this VRF only when the session is there and nothing is missing
			if doubt, look := advertisedEmptyDoubt(ctx, s, in.NetworkID, sid, in.Device, peer, firstNonEmpty(in.VRF, "default"), sameVRF, trunc, unreadable, keys(elsewhere)); doubt != "" {
				why, next, empty = doubt, look, false
			}
		}
		if empty {
			// collected and empty is an answer: zero prefixes, said as such ("advertises nothing" and "not known" must differ)
			finding := fmt.Sprintf("%s advertises 0 IPv4 prefixes to %s in VRF %s: %s", in.Device, peer, firstNonEmpty(in.VRF, "default"), why)
			if received {
				finding = fmt.Sprintf("%s accepted 0 IPv4 prefixes from %s in VRF %s: %s", in.Device, peer, firstNonEmpty(in.VRF, "default"), why)
			}
			d := map[string]any{"device": in.Device, "peer": peer.String(), "vrf": firstNonEmpty(in.VRF, "default"), "prefixes": []any{}, "total": 0, "rib_collected": true, "snapshot_id": sid}
			return result.Build(inspectBGPNeighborsName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: lim[2:], // not the two "no rows is not proof" lines: here the RIB was read and is empty
				NextActions: next, Evidence: []result.Evidence{result.NewEvidence(result.EvState, "runNqeQuery", cx.SnapshotID, d, finding)}})
		}
		lim = append([]string{why}, lim...)
		return result.NewUnknown(inspectBGPNeighborsName, fmt.Sprintf("No IPv4 prefixes found in %s for %s and peer %s: %s", ribName, in.Device, peer, why), cx, lim, result.Options{NextActions: next})
	}
	all := make([]netip.Prefix, 0, len(seen))
	for p := range seen {
		all = append(all, p)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Bits() != all[j].Bits() {
			return all[i].Bits() < all[j].Bits()
		}
		return all[i].Addr().Less(all[j].Addr())
	})
	// the minimal covering set: shortest first, drop anything inside one already kept
	var kept []netip.Prefix
	for _, p := range all {
		if received { // a received list is not aggregated: it is the list to pick a prefix to withdraw from
			kept = append(kept, p)
			continue
		}
		covered := false
		for _, k := range kept {
			if k.Bits() <= p.Bits() && k.Contains(p.Addr()) {
				covered = true
				break
			}
		}
		if !covered {
			kept = append(kept, p)
		}
	}
	list := kept
	if len(outside) > 0 {
		list = nil
		for _, p := range kept {
			inside := false
			for _, o := range outside {
				if o.Bits() <= p.Bits() && o.Contains(p.Addr()) {
					inside = true
					break
				}
			}
			if !inside {
				list = append(list, p)
			}
		}
	}
	by16 := map[string]int{}
	for _, p := range list {
		key := p.String()
		if p.Addr().Is4() && p.Bits() >= 16 {
			key = netip.PrefixFrom(p.Addr(), 16).Masked().String()
		}
		by16[key]++
	}
	nullLocalPref := 0
	rowsOut := make([]map[string]any, 0, len(list))
	byOrigin, byNextHop, byOriginCode := map[string]int{}, map[string]int{}, map[string]int{}
	for _, p := range list {
		a := info[p]
		row := map[string]any{"prefix": p.String(), "origin_type": originType(a.nextHop), "next_hop": nilIfEmpty(a.nextHop), "origin_code": nilIfEmpty(a.origin), "as_path_length": len(a.asPath)}
		if len(a.asPath) > 0 {
			row["as_path"] = strings.Join(a.asPath, " ")
		}
		if received {
			row["local_pref"] = a.localPref // null when the snapshot does not report it
			if a.localPref == nil {
				nullLocalPref++
			}
		}
		rowsOut = append(rowsOut, row)
		byOrigin[originType(a.nextHop)]++
		if a.nextHop != "" && originType(a.nextHop) == "learned" {
			byNextHop[a.nextHop]++
		}
		if a.origin != "" {
			byOriginCode[a.origin]++
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultAdvertisedRows
	}
	win, omitted, ok := window(rowsOut, min(limit, maxAdvertisedRows), in.Offset, defaultAdvertisedRows, maxAdvertisedRows, "prefixes")
	if !ok {
		return result.NewUnknown(inspectBGPNeighborsName, fmt.Sprintf("Offset %d is beyond the %d prefixes", in.Offset, len(list)), cx, []string{"offset is past the end of the list"}, result.Options{})
	}
	finding := fmt.Sprintf("%s advertises %d distinct IPv4 prefixes to %s in VRF %s (%d after dropping those inside another advertised prefix)", in.Device, len(seen), peer, firstNonEmpty(in.VRF, "default"), len(kept))
	if received {
		finding = fmt.Sprintf("%s received %d distinct IPv4 prefixes from %s in VRF %s (Adj-RIB-In after input policy)", in.Device, len(seen), peer, firstNonEmpty(in.VRF, "default"))
	}
	if len(outside) > 0 {
		finding += fmt.Sprintf("; %d of those lie outside %s", len(list), strings.Join(adv.Outside, ", "))
	}
	var limits []string
	limits = append(limits,
		"read from the device's Adj-RIB-Out after output policy (not the route-map: that is not in Forward's model), IPv4 unicast, for this peer address and VRF; only Junos, IOS, IOS-XE, NX-OS and IOS-XR devices report it",
		"the list is the minimal covering set: a prefix inside another advertised prefix is dropped, so it has fewer entries than the neighbor's advertised_prefixes counter and adj_rib_out_distinct_prefixes; the distinct count above is before dropping",
		"outside means not inside any given block: a prefix wider than a block, or one that overlaps it without being inside, is listed as outside; check those by hand",
		"origin_type is read from the path's next hop: local means 0.0.0.0 (the device itself originates or redistributes the route), learned means a next hop elsewhere (re-advertised from a peer: learned_by_next_hop says which); as_path and origin_code are the path attributes of the active path. Communities are NOT in Forward's model, so which prefixes carry a given community, and the route-map that decides what is sent, are read from the device files (reference/policy.md)",
		"by_containing_16 groups IPv4 prefixes by their /16 (a prefix shorter than /16 is its own group)")
	if received {
		limits = []string{
			"read from the device's Adj-RIB-In after input policy (what the device accepted from this peer; routes the policy denied are not listed), IPv4 unicast, for this peer address and VRF; it exists only where received BGP advertisements are collected on the device (collectBgpAdvertisements on, BGP table type BOTH or ADJ_RIB_IN covering the peer), so no rows can mean not collected",
			"every distinct prefix is listed (no aggregation); the count can differ from the neighbor's received_prefixes counter, which counts routes before policy and across families",
			"use a row's vrf, the peer and the prefix as the key of a BGP withdraw in edit-change-set bgp_advertisements; a withdraw is ignored when the key matches no received advertisement",
			"by_containing_16 groups IPv4 prefixes by their /16 (a prefix shorter than /16 is its own group)",
			"on a PREDICTED snapshot this is the snapshot's modelled Adj-RIB-In, not the forwarding table: a route staged with an inject was seen in the forwarding table but not in this list, and a withdrawn route can still be listed here after the forwarding entry moved (both reported), so read the forwarding entry (an NQE read of the device's routes, or verify-change) as the authority for what the device forwards; whether an injected route passed input policy is not reported by either read"}
		if nullLocalPref > 0 && nullLocalPref == len(rowsOut) {
			limits = append(limits, "local preference is not reported on these routes (null on every row): it is not modelled for them or not set, so a staged local-preference change cannot be read back here")
		}
	}
	if other > 0 {
		limits = append(limits, fmt.Sprintf("%d more route(s) go to this peer address in other VRFs or address families and are not counted", other))
	}
	if trunc {
		limits = append(limits, fmt.Sprintf("the %s read was cut at %d rows, so the list may be incomplete", ribName, maxAdvertisedRead))
	}
	if unreadable > 0 {
		limits = append(limits, fmt.Sprintf("%d IPv4 route(s) in this VRF have a prefix that could not be read and are not in the list", unreadable))
	}
	groups := make([]map[string]any, 0, len(by16))
	for k, n := range by16 {
		groups = append(groups, map[string]any{"block": k, "prefixes": n})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i]["prefixes"].(int) != groups[j]["prefixes"].(int) {
			return groups[i]["prefixes"].(int) > groups[j]["prefixes"].(int)
		}
		return groups[i]["block"].(string) < groups[j]["block"].(string)
	})
	d := map[string]any{"device": in.Device, "peer": peer.String(), "vrf": firstNonEmpty(in.VRF, "default"), "distinct_prefixes": len(seen), "after_dropping_covered": len(kept),
		"listed": len(list), "by_origin_type": byOrigin, "learned_by_next_hop": topDeviceCountRowsNamed(byNextHop, 10, "prefixes"), "by_origin_code": byOriginCode, "outside_filter": adv.Outside, "by_containing_16": groups, "offset": in.Offset, "prefixes": win}
	next := []string{"edit-internet-exclusions", "inspect-topology"}
	if received {
		next = []string{"edit-change-set", "verify-change"}
	}
	return result.Build(inspectBGPNeighborsName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted,
		NextActions: next, Evidence: []result.Evidence{result.NewEvidence(result.EvState, "runNqeQuery", cx.SnapshotID, d, finding)}})
}

// parseAdvertised reads the advertised option; ok is false when it is absent.
func parseAdvertised(raw json.RawMessage) (advertisedInput, bool, error) {
	var probe struct {
		Advertised *advertisedInput `json:"advertised"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return advertisedInput{}, false, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if probe.Advertised == nil {
		return advertisedInput{}, false, nil
	}
	return *probe.Advertised, true, nil
}

// ipv4UnicastFamily is the family name of plain IPv4 routes: IPV4_ANY is Juniper's name for it. L3VPN_IPV4_UNICAST is another family.
func ipv4UnicastFamily(afi string) bool {
	a := strings.ToUpper(strings.TrimSpace(afi))
	return a == "IPV4_UNICAST" || a == "IPV4_ANY"
}

// originType says where an advertised route came from, by its next hop: 0.0.0.0 or :: is the device's own (originated or redistributed), anything else was learned from a peer.
func originType(nextHop string) string {
	switch strings.TrimSpace(nextHop) {
	case "":
		return "unknown"
	case "0.0.0.0", "::":
		return "local"
	}
	return "learned"
}

// advertisedWhyNone says why a device's RIB gave no prefixes for a peer, so an unknown is never read as "advertises nothing": the device
// is not in the snapshot, Forward holds no BGP RIB for it, the RIB has no such peer, the session's RIB was not collected, or it was collected and holds
// nothing for IPv4 unicast in that VRF. It reads two small things; when a read fails it says so instead of guessing.
func advertisedWhyNone(ctx context.Context, s session.Session, network, sid, device string, peer netip.Addr, received bool, ribName string) (why string, next []string, collectedEmpty bool) {
	// the two directions differ in what is unknown, in how Forward gets it, and in what an empty list says
	rib, unknown := "adjRibOutPost", "what it sends to the peer is unknown, not nothing"
	how := "Forward reads it from the device's advertised-routes output, which only some platforms provide (Junos, IOS, IOS-XE, NX-OS and IOS-XR for Adj-RIB-Out) and only when that command is collected"
	none := "by Forward's data the device sends this peer nothing there"
	if received {
		rib, unknown = "adjRibInPost", "what the peer sent is unknown, not nothing"
		how = "Forward has it only where received BGP advertisements are collected on the device (collectBgpAdvertisements on, BGP table type BOTH or ADJ_RIB_IN covering the peer)"
		none = "this is the list after input policy, where routes the policy denied are not listed, so the peer may have sent some"
	}
	collect := []string{"inspect-device-files", "edit-source"}
	devRows, _, _, err := s.RunNQEAll(ctx, network, sid, `foreach device in network.devices
where device.name == "`+device+`"
select {os: device.platform.os, rib: isPresent(device.bgpRib)}`, 10)
	if err != nil {
		return fmt.Sprintf("why is not known: reading the device failed (%v)", err), []string{"inspect-bgp-neighbors"}, false
	}
	if len(devRows) == 0 {
		return fmt.Sprintf("no device named %q is in this snapshot", device), []string{"inspect-inventory"}, false
	}
	osName := firstNonEmpty(str(devRows[0]["os"]), "unknown OS")
	if b, _ := devRows[0]["rib"].(bool); !b {
		return fmt.Sprintf("Forward holds no BGP RIB for %s (%s): its BGP tables were not collected or are not modelled for this platform, so %s; inspect-device-files shows which BGP commands were collected", device, osName, unknown), collect, false
	}
	nRows, _, _, err := s.RunNQEAll(ctx, network, sid, `foreach device in network.devices
where device.name == "`+device+`"
where isPresent(device.bgpRib)
foreach afi in device.bgpRib.afiSafis
foreach n in afi.neighbors
where n.neighborAddress == ipAddress("`+peer.String()+`")
select {afi: afi.afiSafiName, present: isPresent(n.`+rib+`)}`, 100)
	if err != nil {
		return fmt.Sprintf("why is not known: reading the session's RIB entry failed (%v)", err), []string{"inspect-bgp-neighbors"}, false
	}
	if len(nRows) == 0 {
		return fmt.Sprintf("%s's BGP RIB (%s) has no entry for peer %s in any address family: check the peer address and VRF (inspect-bgp-neighbors lists the device's peers)", device, osName, peer), []string{"inspect-bgp-neighbors"}, false
	}
	collected := false
	for _, r := range nRows {
		if p, _ := r["present"].(bool); p && ipv4UnicastFamily(str(r["afi"])) {
			collected = true
		}
	}
	if !collected {
		return fmt.Sprintf("the %s for this session was not collected: %s (%s) has the peer in its BGP RIB but no %s for it in IPv4 unicast. %s, so %s; inspect-device-files shows the collected commands and edit-source adds a command group", ribName, device, osName, ribName, how, unknown), collect, false
	}
	return fmt.Sprintf("the %s for this session was collected (%s) and holds no IPv4 unicast route in the VRF asked: %s; rows in other VRFs or families are listed below when there are any", ribName, osName, none), []string{"inspect-bgp-neighbors"}, true
}

// advertisedEmptyDoubt says why a collected RIB with no route in the VRF asked is still not "nothing there": the route read was cut, a prefix could not be read, IPv4 routes to this
// peer are in another VRF or family, or the VRF asked is not known to hold a session with this peer. Empty when none of these holds.
func advertisedEmptyDoubt(ctx context.Context, s session.Session, network, sid, device string, peer netip.Addr, vrf string, sameVRF func(string) bool, cut bool, unreadable int, elsewhere []string) (string, []string) {
	again := []string{"inspect-bgp-neighbors"}
	if cut {
		return fmt.Sprintf("the route read was cut at %d rows, so a route in VRF %s may be missing", maxAdvertisedRead, vrf), again
	}
	if unreadable > 0 {
		return fmt.Sprintf("%d IPv4 route(s) were found in VRF %s, but their prefix could not be read", unreadable, vrf), again
	}
	if len(elsewhere) > 0 {
		return fmt.Sprintf("there is none in VRF %s, but IPv4 routes between them were found in %s: check the vrf given", vrf, strings.Join(elsewhere, "; ")), again
	}
	rows, _, trunc, err := s.RunNQEAll(ctx, network, sid, `foreach device in network.devices
where device.name == "`+device+`"
foreach instance in device.networkInstances
foreach protocol in instance.protocols
where isPresent(protocol.bgp)
foreach n in protocol.bgp.neighbors
select {session: instance.name, peer: n.neighborAddress}`, maxModelRows)
	if err != nil {
		return fmt.Sprintf("whether VRF %s holds a session with this peer is not known: reading the device's BGP sessions failed (%v)", vrf, err), again
	}
	in := map[string]bool{}
	for _, r := range rows {
		if a, perr := netip.ParseAddr(strings.TrimSpace(str(r["peer"]))); perr == nil && a == peer {
			if sameVRF(str(r["session"])) {
				return "", nil
			}
			in[str(r["session"])] = true
		}
	}
	switch {
	case trunc:
		return fmt.Sprintf("whether VRF %s holds a session with this peer is not known: the read of the device's BGP sessions was cut at %d rows", vrf, maxModelRows), again
	case len(in) > 0:
		return fmt.Sprintf("VRF %s holds no session with this peer; the session is in VRF %s: give that vrf", vrf, strings.Join(keys(in), ", ")), again
	}
	return fmt.Sprintf("no VRF of this device holds a session with this peer in Forward's model, so an empty list for VRF %s is not proof", vrf), again
}
