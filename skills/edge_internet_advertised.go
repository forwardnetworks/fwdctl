package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// The internet_advertised view of inspect-edge: which prefixes the network advertises to the internet, and whether given addresses are
// among them. Forward does not say which BGP session is an internet session, so each external session gets a class with the reason in
// words. An answer is "no" only when nothing that could change it is unknown.

type internetAdvertisedInput struct {
	NetworkID  string `json:"network_id"`
	VRF        string `json:"vrf"`
	Device     string `json:"device"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
	SnapshotID string `json:"snapshot_id"`
	Advertised struct {
		Addresses     []string `json:"addresses"`
		InternetAS    []int64  `json:"internet_as"`
		NotInternetAS []int64  `json:"not_internet_as"`
	} `json:"advertised"`
}

const (
	defaultAdvertisedPage = 50
	maxAdvertisedPage     = 200
	maxAdvertisedAsked    = 50  // addresses in one call
	maxEdgeSessionRows    = 200 // session rows in the evidence
	maxEdgeOtherGroups    = 50  // groups of the sessions that are not internet or undetermined
	maxAdvertisedBy       = 50  // prefixes named under one address
	maxNamedSessions      = 10  // sessions named in one sentence or under one prefix
	maxQueryNames         = 500 // names written into a query; with more, the query reads every device and the rows are filtered here
)

// Classes of an external session, and what is known of what it sends.
const (
	classInternet     = "internet"
	classNotInternet  = "not_internet"
	classInternal     = "internal"
	classUndetermined = "undetermined"
	classCloud        = "cloud"
	classPrivate      = "private"

	ribCollected    = "collected"
	ribNotCollected = "not_collected"
	ribIncomplete   = "incomplete"
	ribIPv6Only     = "ipv6_only"
	ribDown         = "down"
)

// cloudPrivateAS are the AS numbers cloud providers use on private connections: a session to one is not internet transit.
var cloudPrivateAS = map[int64]string{7224: "AWS Direct Connect", 12076: "Azure ExpressRoute", 16550: "Google Cloud Interconnect", 31898: "Oracle FastConnect"}

var (
	ipv6Global = netip.MustParsePrefix("2000::/3")
	ipv6Doc    = netip.MustParsePrefix("2001:db8::/32")
)

// devicePeer is a BGP peer as the device's RIB knows it: per device, not per VRF.
type devicePeer struct {
	Device string
	Peer   netip.Addr
}

type sessionKey struct {
	devicePeer
	VRF string // "default" for the default VRF, however the model writes it
}

type edgeSession struct {
	neighborRow
	key             sessionKey
	class, basis    string
	rib, ribReason  string
	sent            []netip.Prefix // distinct, sorted; what is known to be sent
	needsShareCheck bool           // rule 8 still has to look at what the session sends
}

func (e *edgeSession) name() string {
	return fmt.Sprintf("%s %s %s", e.Device, e.key.VRF, e.Peer)
}
func (e *edgeSession) ref() map[string]any {
	return map[string]any{"device": e.Device, "vrf": e.key.VRF, "peer": e.Peer}
}
func (e *edgeSession) candidate() bool {
	return e.class == classInternet || e.class == classUndetermined
}
func (e *edgeSession) unknownRIB() bool {
	return e.rib == ribNotCollected || e.rib == ribIncomplete
}
func (e *edgeSession) down() bool {
	return !e.Enabled || e.State != "" && !strings.EqualFold(e.State, "ESTABLISHED")
}

// carriesIPv4 is false for a session that cannot send an IPv4 prefix, so it can never stand for "nothing is advertised".
func (e *edgeSession) carriesIPv4() bool {
	return e.rib != ribIPv6Only && !(e.rib == ribDown && !e.PeerAddr.Is4())
}

func vrfOrDefault(v string) string {
	if v == "" || strings.EqualFold(v, "default") {
		return "default"
	}
	return v
}

func internetAdvertised(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in internetAdvertisedInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	asked, named, err := in.check()
	if err != nil {
		return result.Result{}, err
	}
	snap, err := resolveSnapshot(ctx, s, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	cx := modelport.SnapshotContext(in.NetworkID, snap)
	if !session.IsReady(snap) {
		return result.NewUnknown(inspectEdgeName, "No processed snapshot is available to answer from", cx, []string{"no processed snapshot; nothing was measured"},
			result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	sid := modelport.SnapshotID(cx)
	rows, cut, unread, err := loadNeighbors(ctx, s, in.NetworkID, sid)
	if err != nil {
		return result.Result{}, err
	}
	v := newAdvertisedView(rows, cut, in, named)
	v.unread = unread
	v.readRIBs(ctx, s, in.NetworkID, sid)
	v.finishClasses()
	return v.result(in, asked, cx, snap)
}

// check validates the view's own inputs; nothing has been read yet.
func (in *internetAdvertisedInput) check() (asked []netip.Prefix, named map[int64]string, err error) {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, a...)...)
	}
	if in.Offset < 0 {
		return nil, nil, bad("offset must be 0 or more")
	}
	if n := len(in.Advertised.Addresses); n > maxAdvertisedAsked {
		return nil, nil, bad("advertised.addresses takes at most %d entries, got %d", maxAdvertisedAsked, n)
	}
	for _, a := range in.Advertised.Addresses {
		t := strings.TrimSpace(a)
		p, perr := netip.ParsePrefix(t)
		if perr != nil {
			ip, aerr := netip.ParseAddr(t)
			if aerr != nil {
				return nil, nil, bad("advertised.addresses entry %q is not an IPv4 address or CIDR block", a)
			}
			p = netip.PrefixFrom(ip, ip.BitLen())
		}
		if !p.Addr().Is4() {
			return nil, nil, bad("advertised.addresses entry %q is not IPv4; this view reads IPv4 only", a)
		}
		if p.Bits() == 0 {
			return nil, nil, bad("advertised.addresses entry %q has prefix length 0; ask about a block, not everything", a)
		}
		asked = append(asked, p.Masked())
	}
	named = map[int64]string{}
	for _, l := range []struct {
		name, class string
		as          []int64
	}{{"internet_as", classInternet, in.Advertised.InternetAS}, {"not_internet_as", classNotInternet, in.Advertised.NotInternetAS}} {
		for _, as := range l.as {
			if as < 1 || as > 4294967295 {
				return nil, nil, bad("advertised.%s entry %d is not an AS number (1 to 4294967295)", l.name, as)
			}
			if c, ok := named[as]; ok && c != l.class {
				return nil, nil, bad("AS %d is in both advertised.internet_as and advertised.not_internet_as", as)
			}
			named[as] = l.class
		}
	}
	return asked, named, nil
}

type advertisedView struct {
	ebgp     []*edgeSession // in scope
	ibgp     int
	cut      bool                    // the neighbor read stopped at its bound
	unread   int                     // neighbor rows whose peer address could not be read
	sessions map[sessionKey]bool     // every session of the network, in scope or not
	vrfs     map[devicePeer][]string // the VRFs a device has a session to the peer in
}

func newAdvertisedView(rows []neighborRow, cut bool, in internetAdvertisedInput, named map[int64]string) *advertisedView {
	v := &advertisedView{cut: cut, sessions: map[sessionKey]bool{}, vrfs: map[devicePeer][]string{}}
	modelledAS := map[int64]bool{}
	var unique []*edgeSession
	at := map[sessionKey]*edgeSession{}
	for _, n := range rows {
		e := &edgeSession{neighborRow: n, key: sessionKey{devicePeer{n.Device, n.PeerAddr}, vrfOrDefault(n.VRF)}}
		if first := at[e.key]; first != nil {
			if first.down() && !e.down() { // two entries for one session: the one that is up is the one that sends
				first.neighborRow = n
			}
			continue
		}
		at[e.key], v.sessions[e.key] = e, true
		v.vrfs[e.key.devicePeer] = append(v.vrfs[e.key.devicePeer], e.key.VRF)
		unique = append(unique, e)
		for _, as := range []int64{n.ASNumber, n.LocalAS} {
			if as != 0 {
				modelledAS[as] = true
			}
		}
	}
	for _, e := range unique {
		if in.Device != "" && e.Device != in.Device || in.VRF != "" && e.key.VRF != vrfOrDefault(in.VRF) {
			continue
		}
		if e.ibgp() {
			v.ibgp++
			continue
		}
		e.classify(named, modelledAS)
		v.ebgp = append(v.ebgp, e)
	}
	return v
}

// ibgp: the model's own word first. localAS alone is not enough: the model fills it only for an eBGP peer with a local AS configured.
func (e *edgeSession) ibgp() bool {
	if e.PeerType != "" {
		return strings.EqualFold(e.PeerType, "INTERNAL")
	}
	return e.PeerAS != 0 && (e.PeerAS == e.ASNumber || e.PeerAS == e.LocalAS)
}

// classify applies the rules in order; the first that fits decides. The last one also depends on what the session sends, so it is left
// to finishClasses (needsShareCheck).
func (e *edgeSession) classify(named map[int64]string, modelledAS map[int64]bool) {
	words := map[string]bool{}
	for _, w := range append(tokens(e.VRF), tokens(e.Description)...) {
		words[w] = true
	}
	hint := vrfHint(e.VRF)
	saysInternet := hint == "internet" || words["internet"] || words["inet"] || words["isp"]
	saysPartner := words["partner"] || words["extranet"] || words["mpls"]
	saysWAN := hint == "wan" || words["wan"]
	private := asClass(e.PeerAS, 0, false) == "private"
	set := func(class, basis string) { e.class, e.basis = class, basis }
	switch {
	case named[e.PeerAS] == classInternet && e.PeerAS != 0:
		set(classInternet, "the caller named this peer AS in internet_as")
	case named[e.PeerAS] == classNotInternet && e.PeerAS != 0:
		set(classNotInternet, "the caller named this peer AS in not_internet_as")
	case e.PeerDevice != "":
		set(classInternal, "the peer is a modelled device")
	case e.PeerAS == 0:
		set(classUndetermined, "the peer AS is not known")
	case e.PeerType == "" && e.ASNumber == 0 && e.LocalAS == 0:
		set(classUndetermined, "neither the peer type nor the device's own AS is known, so an internal (iBGP) session cannot be ruled out")
	case cloudPrivateAS[e.PeerAS] != "":
		set(classCloud, "the peer AS is the one "+cloudPrivateAS[e.PeerAS]+" uses on private connections")
	case private && saysInternet:
		set(classUndetermined, "the peer AS is private, but the VRF or the description says internet")
	case private:
		set(classPrivate, "the peer AS is private and no name says internet")
	case saysPartner:
		set(classUndetermined, "the peer AS is public, but the VRF or the description names a partner, an extranet or MPLS")
	case modelledAS[e.PeerAS]:
		set(classUndetermined, "the peer AS is also the AS of a modelled device, so this may be the network's own")
	case saysInternet:
		set(classInternet, "the peer AS is public and the VRF or the description says internet")
	case saysWAN:
		set(classUndetermined, "the peer AS is public, but the VRF or the description says WAN, as on a carrier's private network")
	case !publicPeer(e.PeerAddr):
		set(classUndetermined, "the peer AS is public, but the peer address is not")
	default:
		set(classInternet, "the peer AS and the peer address are public and no name says otherwise")
		e.needsShareCheck = true
	}
}

func publicPeer(a netip.Addr) bool {
	if a.Is4() {
		return isPublicV4(a)
	}
	return ipv6Global.Contains(a) && !ipv6Doc.Contains(a)
}

// nonPublicPrefix is a prefix wholly inside one non-public block. The default route is neither.
func nonPublicPrefix(p netip.Prefix) bool {
	if p.Bits() == 0 {
		return false
	}
	for _, b := range nonPublicV4 {
		if b.Bits() <= p.Bits() && b.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

func (v *advertisedView) finishClasses() {
	for _, e := range v.ebgp {
		if !e.needsShareCheck {
			continue
		}
		total, private := 0, 0
		for _, p := range e.sent {
			if p.Bits() == 0 {
				continue
			}
			total++
			if nonPublicPrefix(p) {
				private++
			}
		}
		switch {
		case 2*private > total:
			e.class, e.basis = classUndetermined, fmt.Sprintf("the peer AS and address are public, but %d of %d prefixes it is sent are not public, as on a carrier's private network", private, total)
		case e.unknownRIB() || e.rib == ribDown:
			e.basis += "; the share of non-public prefixes it is sent was not checked, because what it is sent is not fully known"
		}
	}
}

// ---- what each session sends ----

// nqeNames is the query line that keeps only these names, or "" when they cannot be written into a query (then every row is read and
// filtered here).
func nqeNames(field, format string, names map[string]bool) string {
	if len(names) > maxQueryNames {
		return ""
	}
	l := keys(names)
	for i, n := range l {
		if strings.ContainsAny(n, "\"\\\n") {
			return ""
		}
		l[i] = fmt.Sprintf(format, n)
	}
	return "where " + field + " in [" + strings.Join(l, ", ") + "]\n"
}

func (v *advertisedView) readRIBs(ctx context.Context, s session.Session, network, sid string) {
	devices, peers := map[string]bool{}, map[string]bool{}
	var open []*edgeSession
	for _, e := range v.ebgp {
		if !e.candidate() {
			continue
		}
		if e.down() {
			e.rib, e.ribReason = ribDown, "the session is "+strings.ToLower(firstNonEmpty(e.State, "not up"))+", so it sends nothing now"
			if !e.Enabled {
				e.ribReason = "the neighbor is disabled, so it sends nothing"
			}
			continue
		}
		open = append(open, e)
		devices[e.Device], peers[e.Peer] = true, true
	}
	if len(open) == 0 {
		return
	}
	onDevices := nqeNames("device.name", `"%s"`, devices)
	toPeers := nqeNames("n.neighborAddress", `ipAddress("%s")`, peers)

	// the device's OS and whether it has a BGP RIB: only explains a missing list, so a failure here is said in that reason
	osOf, noRIB := map[string]string{}, map[string]bool{}
	devRows, _, _, devErr := s.RunNQEAll(ctx, network, sid, `foreach device in network.devices
`+onDevices+`select {device: device.name, os: device.platform.os, rib: isPresent(device.bgpRib)}`, maxModelRows)
	for _, r := range devRows {
		osOf[str(r["device"])] = str(r["os"])
		if has, ok := r["rib"].(bool); ok && !has {
			noRIB[str(r["device"])] = true
		}
	}

	ribOf := func(r map[string]any) (devicePeer, bool) {
		a, err := netip.ParseAddr(strings.TrimSpace(str(r["peer"])))
		return devicePeer{str(r["device"]), a}, err == nil
	}
	neighbors := `foreach device in network.devices
` + onDevices + `where isPresent(device.bgpRib)
foreach afi in device.bgpRib.afiSafis
`
	// ipv4: an Adj-RIB-Out for IPv4 unicast; vpn4: one for another IPv4 family; other: seen in a family that is not IPv6
	type peerRIB struct{ seen, ipv4, vpn4, other bool }
	ribs := map[devicePeer]*peerRIB{}
	ribRows, _, ribCut, ribErr := s.RunNQEAll(ctx, network, sid, neighbors+`foreach n in afi.neighbors
`+toPeers+`select {device: device.name, peer: n.neighborAddress, afi: afi.afiSafiName, present: isPresent(n.adjRibOutPost)}`, maxModelRows)
	ribUnread, routeUnread := 0, 0
	for _, r := range ribRows {
		k, ok := ribOf(r)
		if !ok {
			ribUnread++
			continue
		}
		p := ribs[k]
		if p == nil {
			p = &peerRIB{}
			ribs[k] = p
		}
		p.seen = true
		afi := str(r["afi"])
		p.other = p.other || !strings.Contains(afi, "IPV6")
		if present, _ := r["present"].(bool); present {
			p.ipv4 = p.ipv4 || ipv4UnicastFamily(afi)
			p.vpn4 = p.vpn4 || !ipv4UnicastFamily(afi) && strings.Contains(afi, "IPV4")
		}
	}

	sent := map[sessionKey]map[netip.Prefix]bool{}
	routeRows, _, routeCut, routeErr := s.RunNQEAll(ctx, network, sid, neighbors+`where afi.afiSafiName in [AfiSafiType.IPV4_UNICAST, AfiSafiType.IPV4_ANY]
foreach n in afi.neighbors
`+toPeers+`where isPresent(n.adjRibOutPost)
foreach route in n.adjRibOutPost.routes
select distinct {device: device.name, peer: n.neighborAddress, afi: afi.afiSafiName, vrf: route.vrf, prefix: route.prefix}`, maxModelRows)
	routeVRFs := map[devicePeer]map[string]bool{}
	for _, r := range routeRows {
		k, ok := ribOf(r)
		p, perr := netip.ParsePrefix(strings.TrimSpace(str(r["prefix"])))
		if !ok || perr != nil {
			routeUnread++
			continue
		}
		if !p.Addr().Is4() || !ipv4UnicastFamily(str(r["afi"])) {
			continue
		}
		sk := sessionKey{k, vrfOrDefault(str(r["vrf"]))}
		if sent[sk] == nil {
			sent[sk] = map[netip.Prefix]bool{}
		}
		sent[sk][p.Masked()] = true
		if routeVRFs[k] == nil {
			routeVRFs[k] = map[string]bool{}
		}
		routeVRFs[k][sk.VRF] = true
	}

	for _, e := range open {
		k := e.key.devicePeer
		for p := range sent[e.key] {
			e.sent = append(e.sent, p)
		}
		sortPrefixes(e.sent)
		rib := ribs[k]
		if rib == nil {
			rib = &peerRIB{}
		}
		var stray, elsewhere []string
		for _, vrf := range keys(routeVRFs[k]) {
			if !v.sessions[sessionKey{k, vrf}] {
				stray = append(stray, vrf)
			}
			if vrf != e.key.VRF {
				elsewhere = append(elsewhere, vrf)
			}
		}
		osName := firstNonEmpty(osOf[e.Device], "OS not known")
		incomplete := func(format string, a ...any) { e.rib, e.ribReason = ribIncomplete, fmt.Sprintf(format, a...) }
		missing := func(format string, a ...any) { e.rib, e.ribReason = ribNotCollected, fmt.Sprintf(format, a...) }
		switch {
		case ribErr != nil:
			incomplete("the read of which peers have an Adj-RIB-Out failed: %v", ribErr)
		case routeErr != nil:
			incomplete("the read of the advertised prefixes failed: %v", routeErr)
		case routeCut:
			incomplete("the read of the advertised prefixes did not return every row (its bound is %d), so more may be sent", maxModelRows)
		case routeUnread > 0:
			incomplete("%d advertised route(s) could not be read (no valid peer address or prefix), so more may be sent", routeUnread)
		case ribUnread > 0 && !rib.ipv4:
			incomplete("%d RIB entr(ies) could not be read (no valid peer address), so this peer may have an Adj-RIB-Out in IPv4 unicast", ribUnread)
		case ribCut && !rib.ipv4: // families read so far prove nothing about the ones not read
			incomplete("the read of which peers have an Adj-RIB-Out did not return every row (its bound is %d), and none for this peer in IPv4 unicast was among them", maxModelRows)
		case len(stray) > 0:
			incomplete("the RIB has routes for this peer in VRF %s, where the device has no session to it, so they may belong to this session", joinTop(stray, 6))
		case len(e.sent) == 0 && len(elsewhere) > 0:
			incomplete("the RIB has routes for this peer only in VRF %s, so whether this session sends any cannot be told", joinTop(elsewhere, 6))
		case len(e.sent) == 0 && rib.ipv4 && e.Advertised != nil && *e.Advertised > 0:
			incomplete("the Adj-RIB-Out is empty, but the device's own counter says it advertises %d prefixes", *e.Advertised)
		case len(e.sent) == 0 && rib.ipv4 && rib.vpn4:
			incomplete("the IPv4 unicast Adj-RIB-Out is empty, but the peer has one in another IPv4 family, which may hold this VRF's routes")
		case !e.PeerAddr.Is4() && rib.seen && !rib.other:
			e.rib, e.ribReason = ribIPv6Only, "the device's RIB has this peer in IPv6 families only, so it is sent no IPv4"
		case rib.ipv4:
			e.rib = ribCollected
		case rib.seen:
			missing("the device (%s) has the peer in its BGP RIB, but no Adj-RIB-Out for it in IPv4 unicast was collected", osName)
		case noRIB[e.Device]:
			missing("Forward holds no BGP RIB for the device (%s): it was not collected, or is not modelled for this platform", osName)
		case devErr != nil:
			missing("the RIB read has no entry for this peer, and whether the device has a BGP RIB is not known: reading the device failed: %v", devErr)
		default:
			missing("the device's BGP RIB (%s) has no entry for this peer", osName)
		}
	}
}

func sortPrefixes(l []netip.Prefix) {
	sort.Slice(l, func(i, j int) bool {
		if c := l[i].Addr().Compare(l[j].Addr()); c != 0 {
			return c < 0
		}
		return l[i].Bits() < l[j].Bits()
	})
}

// ---- the answer ----

type addressAnswer struct {
	verdict string
	row     map[string]any
}

// answer says whether one block is advertised to the internet. sent maps each prefix sent to internet sessions to the sessions.
func (v *advertisedView) answer(a netip.Prefix, order []netip.Prefix, sent map[netip.Prefix][]*edgeSession, unknowns []string) addressAnswer {
	row := map[string]any{"address": a.String()}
	if nonPublicPrefix(a) {
		row["public"] = false
	}
	var by, inside []netip.Prefix
	contained := false
	for _, p := range order {
		if p.Bits() == 0 || !p.Overlaps(a) { // a default route covers nothing
			continue
		}
		by = append(by, p)
		if p.Bits() <= a.Bits() {
			contained = true
		} else {
			inside = append(inside, p)
		}
	}
	verdict := "no"
	switch {
	case contained || coversBlock(a, inside):
		verdict = "yes"
	case len(by) > 0:
		verdict = "partial"
	}
	if len(by) > 0 {
		shown, total := result.CapRow(by, maxAdvertisedBy)
		rows := make([]map[string]any, 0, len(shown))
		for _, p := range shown {
			r := map[string]any{"prefix": p.String()}
			nameSessions(r, sent[p])
			rows = append(rows, r)
		}
		row["by"] = rows
		if total > len(shown) {
			row["by_total"] = total
		}
	}
	if verdict != "yes" {
		why := append([]string{}, unknowns...)
		var und []string
		for _, e := range v.ebgp {
			if e.class != classUndetermined {
				continue
			}
			for _, p := range e.sent {
				if p.Bits() != 0 && p.Overlaps(a) {
					und = append(und, e.name())
					break
				}
			}
		}
		if len(und) > 0 {
			why = append(why, "a session that may or may not be an internet session sends a prefix overlapping it: "+joinTop(und, maxNamedSessions))
		}
		if len(why) > 0 {
			row["why"] = why
			if verdict == "no" {
				verdict = "unknown"
			}
		}
	}
	row["advertised_to_internet"] = verdict
	return addressAnswer{verdict, row}
}

// coversBlock reports whether prefixes inside a, sorted by address then length, together hold every address of a.
func coversBlock(a netip.Prefix, inside []netip.Prefix) bool {
	var held uint64
	var last netip.Prefix
	for _, p := range inside {
		if last.IsValid() && last.Overlaps(p) { // sorted, so p is inside last
			continue
		}
		last = p
		held += 1 << (32 - p.Bits())
	}
	return held == 1<<(32-a.Bits())
}

// nameSessions puts the sessions that send a prefix on its row: the first few, and how many there are when that is not all of them.
func nameSessions(row map[string]any, l []*edgeSession) {
	shown, total := result.CapRow(l, maxNamedSessions)
	refs := make([]map[string]any, 0, len(shown))
	for _, e := range shown {
		refs = append(refs, e.ref())
	}
	row["sessions"] = refs
	if total > len(shown) {
		row["sessions_total"] = total
	}
}

// unknowns are the reasons that apply to every address that is not a yes.
func (v *advertisedView) unknowns(in internetAdvertisedInput) []string {
	var why []string
	carries := false
	open := map[string][]string{}
	for _, e := range v.ebgp {
		if e.class == classInternet && e.carriesIPv4() {
			carries = true
		}
		if e.candidate() && e.unknownRIB() {
			open[e.class] = append(open[e.class], e.name())
		}
	}
	if !carries {
		why = append(why, "no internet session that carries IPv4 was found")
	}
	for _, class := range []string{classInternet, classUndetermined} {
		if len(open[class]) > 0 {
			why = append(why, fmt.Sprintf("what these %s sessions send is not fully known: %s", class, joinTop(open[class], maxNamedSessions)))
		}
	}
	if v.unread > 0 {
		why = append(why, fmt.Sprintf("%d BGP neighbor(s) could not be read (no valid peer address), so sessions may be missing", v.unread))
	}
	if v.cut {
		why = append(why, fmt.Sprintf("the session read was cut at its %d-row bound, so sessions may be missing", maxModelRows))
	}
	if n := narrowedBy(in); n != "" {
		why = append(why, "the call was narrowed with "+n+", so other sessions were not looked at")
	}
	return why
}

func narrowedBy(in internetAdvertisedInput) string {
	var l []string
	if in.VRF != "" {
		l = append(l, "vrf")
	}
	if in.Device != "" {
		l = append(l, "device")
	}
	return strings.Join(l, " and ")
}

func (v *advertisedView) result(in internetAdvertisedInput, asked []netip.Prefix, cx result.Context, snap *domain.Snapshot) (result.Result, error) {
	var listed []*edgeSession
	type groupKey struct {
		class string
		as    int64
	}
	groups := map[groupKey]int{}
	basis := map[groupKey]string{}
	sent := map[netip.Prefix][]*edgeSession{}
	internet, internetUnknown, undetermined, undeterminedUnknown, notCollected, incomplete := 0, 0, 0, 0, 0, 0
	known, carry, carryDown := false, 0, 0
	for _, e := range v.ebgp {
		if !e.candidate() {
			k := groupKey{e.class, e.PeerAS}
			groups[k]++
			basis[k] = e.basis
			continue
		}
		listed = append(listed, e)
		unknown := 0
		switch e.rib {
		case ribNotCollected:
			notCollected++
			unknown = 1
		case ribIncomplete:
			incomplete++
			unknown = 1
		}
		if e.class == classUndetermined {
			undetermined++
			undeterminedUnknown += unknown
			continue
		}
		internet++
		internetUnknown += unknown
		known = known || e.rib == ribCollected || len(e.sent) > 0
		if e.carriesIPv4() {
			carry++
			if e.rib == ribDown {
				carryDown++
			}
		}
		for _, p := range e.sent {
			sent[p] = append(sent[p], e)
		}
	}
	order := make([]netip.Prefix, 0, len(sent))
	for p := range sent {
		order = append(order, p)
	}
	sortPrefixes(order)

	var omitted []result.Omission
	d := map[string]any{"snapshot_id": modelport.SnapshotID(cx), "internet_sessions": internet, "undetermined_sessions": undetermined, "ibgp_sessions": v.ibgp, "distinct_prefixes": len(order), "offset": in.Offset}

	sort.SliceStable(listed, func(i, j int) bool {
		a, b := listed[i], listed[j]
		if a.unknownRIB() != b.unknownRIB() {
			return a.unknownRIB()
		}
		if a.class != b.class {
			return a.class == classInternet
		}
		return a.name() < b.name()
	})
	shown, om := result.Cap(listed, maxEdgeSessionRows, "internet and undetermined sessions", "those whose Adj-RIB-Out is not known come first; narrow with vrf or device")
	omitted = append(omitted, om...)
	rows := make([]map[string]any, 0, len(shown))
	for _, e := range shown {
		r := e.ref()
		r["peer_as"], r["class"], r["class_basis"], r["rib"], r["distinct_prefixes"] = e.PeerAS, e.class, e.basis, e.rib, len(e.sent)
		if e.ribReason != "" {
			r["rib_reason"] = e.ribReason
		}
		if e.State != "" {
			r["state"] = e.State
		}
		if e.Description != "" {
			r["description"] = e.Description
		}
		rows = append(rows, r)
	}
	d["sessions"] = rows

	gk := make([]groupKey, 0, len(groups))
	for k := range groups {
		gk = append(gk, k)
	}
	sort.Slice(gk, func(i, j int) bool {
		if gk[i].class != gk[j].class {
			return gk[i].class < gk[j].class
		}
		return gk[i].as < gk[j].as
	})
	gshown, om := result.Cap(gk, maxEdgeOtherGroups, "groups of other sessions (by class and peer AS)", "narrow with vrf or device")
	omitted = append(omitted, om...)
	others := make([]map[string]any, 0, len(gshown))
	for _, k := range gshown {
		others = append(others, map[string]any{"class": k.class, "peer_as": k.as, "sessions": groups[k], "class_basis": basis[k]})
	}
	d["other_sessions"] = others

	count := map[string]int{}
	if len(asked) > 0 {
		unknowns := v.unknowns(in)
		answers := make([]map[string]any, 0, len(asked))
		for _, a := range asked {
			ans := v.answer(a, order, sent, unknowns)
			count[ans.verdict]++
			answers = append(answers, ans.row)
		}
		d["addresses"] = answers
	}

	// the finding
	finding := fmt.Sprintf("%d internet session(s)", internet)
	if internetUnknown > 0 {
		finding += fmt.Sprintf(", %d with an unknown Adj-RIB-Out (so the list may be short)", internetUnknown)
	}
	finding += fmt.Sprintf("; %d distinct prefixes are known to be advertised to them", len(order))
	if len(asked) > 0 {
		finding += fmt.Sprintf("; addresses advertised to the internet: yes %d, partial %d, no %d, unknown %d", count["yes"], count["partial"], count["no"], count["unknown"])
	}
	finding += fmt.Sprintf(" (snapshot %s)", modelport.SnapshotID(cx))

	// the page of prefixes
	pastEnd := in.Offset > 0 && in.Offset >= len(order)
	prefixes := []map[string]any{}
	if pastEnd {
		finding = fmt.Sprintf("Offset %d is past the end of the %d prefixes. ", in.Offset, len(order)) + finding
	} else if len(order) > 0 {
		page, om, _ := window(order, in.Limit, in.Offset, defaultAdvertisedPage, maxAdvertisedPage, "prefixes")
		omitted = append(omitted, om...)
		for _, p := range page {
			r := map[string]any{"prefix": p.String()}
			nameSessions(r, sent[p])
			if nonPublicPrefix(p) {
				r["public"] = false
			}
			prefixes = append(prefixes, r)
		}
	}
	d["prefixes"] = prefixes

	limits := []string{
		"the session classes are inferred from the peer AS, the peer address, names and what is sent; class_basis says how, and advertised.internet_as or advertised.not_internet_as corrects one",
		"advertised means sent to the provider: it may still filter or aggregate the prefix (communities such as no-export are not in Forward's model), and it does not mean reachable",
		"only collected devices are seen: an edge Forward does not collect, or a provider that originates the prefix itself, does not show here",
		"IPv4 only, from the Adj-RIB-Out after output policy, which only some platforms report (Junos, IOS, IOS-XE, NX-OS and IOS-XR)",
	}
	if internetUnknown > 0 {
		limits = append(limits, fmt.Sprintf("%d internet session(s) have an unknown Adj-RIB-Out (rib_reason on the row says why), so the list may be short", internetUnknown))
	}
	if undetermined > 0 {
		l := fmt.Sprintf("%d undetermined session(s) may or may not face the internet; what they send is not in the list", undetermined)
		if undeterminedUnknown > 0 {
			l += fmt.Sprintf("; %d of them with an unknown Adj-RIB-Out", undeterminedUnknown)
		}
		limits = append(limits, l)
	}
	if v.unread > 0 {
		limits = append(limits, fmt.Sprintf("%d BGP neighbor(s) could not be read (no valid peer address): sessions may be missing", v.unread))
	}
	if v.cut {
		limits = append(limits, fmt.Sprintf("the neighbor read was cut at its %d-row bound: sessions may be missing", maxModelRows))
	}
	if n := narrowedBy(in); n != "" {
		limits = append(limits, "the call was narrowed with "+n+": other sessions were not looked at")
	}

	var next []string
	if notCollected > 0 {
		next = append(next, "inspect-device-files", "edit-source")
	}
	if incomplete > 0 || undetermined > 0 || internet == 0 {
		next = append(next, "inspect-bgp-neighbors")
	}
	if len(next) == 0 {
		next = []string{"investigate-reachability"}
	}

	status, confidence := result.OK, result.Inferred // the classes are inferred
	if !known && (carry == 0 || carryDown < carry) || count["unknown"] > 0 || pastEnd {
		status, confidence = result.Unknown, result.NoBasis
	}
	return result.Build(inspectEdgeName, status, finding, confidence, cx, result.Options{Limits: limits, Omitted: omitted, NextActions: next,
		Evidence: []result.Evidence{result.NewEvidence(result.EvNQE, "runNqeQuery", session.SnapshotIDPtr(snap), d, finding)}})
}
