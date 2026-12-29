package fwd

import (
	"context"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

// Path search is bounded by default: at most DefaultMaxResults paths and DefaultMaxSeconds of server time.
const (
	DefaultMaxResults = 20
	DefaultMaxSeconds = 30
)

// SearchPaths runs a bounded path search.
func (s *Session) SearchPaths(ctx context.Context, networkID string, q PathQuery) (PathResult, error) {
	proto, err := ParseProtocol(q.Protocol)
	if err != nil {
		return PathResult{}, err
	}
	maxResults, maxSeconds := q.MaxResults, q.MaxSeconds
	if maxResults <= 0 {
		maxResults = DefaultMaxResults
	}
	if maxSeconds <= 0 {
		maxSeconds = DefaultMaxSeconds
	}
	var returnPaths *int
	if q.ReturnPaths > 0 {
		returnPaths = &q.ReturnPaths
	}
	var withFunctions *bool
	if q.WithNetworkFunctions {
		on := true
		withFunctions = &on
	}
	resp, _, err := s.Client.Networks.Paths(ctx, networkID, ports.PathSearchRequest{
		From: q.From, SrcIP: q.SrcIP, DstIP: q.DstIP, Intent: q.Intent, SnapshotID: q.SnapshotID,
		IPProto: proto, SrcPort: q.SrcPort, DstPort: q.DstPort,
		MaxResults: &maxResults, MaxSeconds: &maxSeconds, IncludeNetworkFunctions: withFunctions,
		MaxReturnPathResults: returnPaths,
	})
	if err != nil {
		return PathResult{}, err
	}
	out := PathResult{TimedOut: resp.TimedOut, TotalType: resp.Info.TotalHits.Type, Paths: convertPaths(resp.Info.Paths), SrcLocationType: resp.SrcIPLocationType, DstLocationType: resp.DstIPLocationType}
	if q.ReturnPaths > 0 {
		out.ReturnPaths = convertPaths(resp.ReturnPathInfo.Paths)
	}
	s.Annotate(intp(len(out.Paths)), out.TotalType == "LOWER_BOUND")
	return out, nil
}

// convertPaths turns the SDK's path results into ours, with each hop's ACLs and security zones when Forward sent them.
func convertPaths(in []ports.NetworkPathResult) []Path {
	var out []Path
	for _, p := range in {
		path := Path{ForwardingOutcome: p.ForwardingOutcome, SecurityOutcome: p.SecurityOutcome}
		for _, h := range p.Hops {
			hop := Hop{Device: h.DeviceName, DisplayName: h.DisplayName,
				IngressInterface: h.IngressInterface, EgressInterface: h.EgressInterface, Behaviors: h.Behaviors, BackfilledFrom: h.BackfilledFrom}
			if nf := h.NetworkFunctions; nf != nil {
				for _, a := range nf.ACL {
					hop.ACLs = append(hop.ACLs, HopACL{Name: a.Name, Context: a.Context, Action: a.Action})
				}
				hop.IngressZone, hop.EgressZone = nf.Ingress.SecurityZone, nf.Egress.SecurityZone
				hop.IngressVRF, hop.EgressVRF = nf.Ingress.L3.VRF, nf.Egress.L3.VRF
			}
			path.Hops = append(path.Hops, hop)
		}
		out = append(out, path)
	}
	return out
}

// SearchPathsBulk runs many path searches against one snapshot in one request and returns one cell per query, in order (POST /networks/{n}/paths-bulk). Hops carry device names only.
func (s *Session) SearchPathsBulk(ctx context.Context, networkID string, queries []PathQuery, o BulkOptions) ([]BulkCell, error) {
	qs := make([]ports.PathQuery, 0, len(queries))
	for _, q := range queries {
		proto, err := ParseProtocol(q.Protocol)
		if err != nil {
			return nil, err
		}
		qs = append(qs, ports.PathQuery{From: q.From, SrcIP: q.SrcIP, DstIP: q.DstIP, IPProto: proto, SrcPort: q.SrcPort, DstPort: q.DstPort})
	}
	opt := ports.PathBulkOptions{SnapshotID: o.SnapshotID, Intent: o.Intent}
	if o.MaxResults > 0 {
		opt.MaxResults = &o.MaxResults
	}
	if o.MaxSeconds > 0 {
		opt.MaxSeconds = &o.MaxSeconds
	}
	if o.MaxOverallSeconds > 0 {
		opt.MaxOverallSeconds = &o.MaxOverallSeconds
	}
	res, _, err := s.Client.Networks.PathsBulk(ctx, networkID, qs, opt)
	if err != nil {
		return nil, err
	}
	out := make([]BulkCell, 0, len(res))
	for _, r := range res {
		if r.Failed || r.Response == nil {
			out = append(out, BulkCell{Failed: true, ErrorMessage: r.ErrorMessage})
			continue
		}
		out = append(out, BulkCell{PathResult: PathResult{TimedOut: r.Response.TimedOut, TotalType: r.Response.Info.TotalHits.Type, Paths: convertPaths(r.Response.Info.Paths)}})
	}
	s.Annotate(intp(len(out)), false)
	return out, nil
}
