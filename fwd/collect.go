package fwd

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

// NewestSnapshot is the newest non-predicted snapshot in ANY state: a failed collection is the point of
// looking. nil means the network has none.
func (s *Session) NewestSnapshot(ctx context.Context, networkID string) (*ports.Snapshot, error) {
	list, _, err := s.Client.Snapshots.List(ctx, networkID, ports.SnapshotListOptions{})
	if err != nil {
		return nil, err
	}
	s.Annotate(intp(len(list)), false)
	var keep []ports.Snapshot
	for _, sn := range list {
		if !sn.Predicted() {
			keep = append(keep, sn)
		}
	}
	if len(keep) == 0 {
		return nil, nil
	}
	sort.SliceStable(keep, func(i, j int) bool { return keep[i].CreatedAt > keep[j].CreatedAt })
	return &keep[0], nil
}

// SnapshotMetrics reads the counts.
func (s *Session) SnapshotMetrics(ctx context.Context, snapshotID string) (Metrics, error) {
	m, _, err := s.Client.Snapshots.Metrics(ctx, snapshotID)
	if err != nil {
		return Metrics{}, err
	}
	return Metrics{SuccessfulDevices: m.NumSuccessfulDevices, FailedDevices: m.NumCollectionFailureDevices,
		ProcessingFailedDevices: m.NumProcessingFailureDevices,
		CollectionFailures:      m.DeviceCollectionFailures, ProcessingFailures: m.DeviceProcessingFailures}, nil
}

// SnapshotExceptions returns the processing exceptions, and false when the caller may not read them (they
// need the DEBUG_SNAPSHOTS permission). "Not read" must be reported as such, never as "none".
func (s *Session) SnapshotExceptions(ctx context.Context, snapshotID string) ([]Exception, bool, error) {
	list, _, err := s.Client.Snapshots.Exceptions(ctx, snapshotID)
	var er *ports.ErrorResponse
	if errors.As(err, &er) && er.Response != nil && (er.Response.StatusCode == 403 || er.Response.StatusCode == 401) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out := make([]Exception, 0, len(list))
	for _, e := range list {
		out = append(out, Exception{Type: e.ExceptionType, Occurrences: e.Occurrences, Devices: e.Devices, StackTrace: e.StackTrace})
	}
	return out, true, nil
}

// Task reads a collector task.
func (s *Session) Task(ctx context.Context, taskID string) (CollectorTask, error) {
	t, _, err := s.Client.CollectorTasks.Get(ctx, taskID)
	if err != nil {
		return CollectorTask{}, err
	}
	return CollectorTask{ID: string(t.ID), Status: t.Status, Type: t.Type, StartedAt: t.StartedAt, FinishedAt: t.FinishedAt}, nil
}

// MissingDevices lists the unmodeled neighbours of a snapshot. Paths through them are incomplete.
func (s *Session) MissingDevices(ctx context.Context, networkID, snapshotID string) ([]MissingDevice, error) {
	list, _, err := s.Client.Devices.Missing(ctx, networkID, snapshotID)
	if err != nil {
		return nil, err
	}
	s.Annotate(intp(len(list)), false)
	out := make([]MissingDevice, 0, len(list))
	for _, d := range list {
		out = append(out, MissingDevice{Name: d.Name, IPAddresses: d.IPAddresses, Vendor: d.Vendor, Type: d.Type, DiscoveryMethod: d.DiscoveryMethod, Neighbors: d.Neighbors})
	}
	return out, nil
}

// SNMPCollection reads the classic sources and their SNMP collection status. Forward sends a status only for a source with SNMP
// collection enabled, so a source with none is "off or never ran", not "succeeded".
func (s *Session) SNMPCollection(ctx context.Context, networkID string) (SNMPState, error) {
	st := SNMPState{Errors: map[string]int{}}
	devs, err := s.ClassicDevices(ctx, networkID)
	if err != nil {
		return st, err
	}
	st.Sources = len(devs)
	for _, d := range devs {
		if d.EnableSNMPCollection != nil && *d.EnableSNMPCollection {
			st.Enabled++
			if d.SNMPCredentialID != "" {
				st.EnabledWithCredential++
			}
		}
	}
	list, _, err := s.Client.ClassicDevices.ListTestStatuses(ctx, networkID)
	if err != nil {
		return st, err
	}
	for _, t := range list {
		if !t.SNMPCollectionReported {
			continue
		}
		st.Reported++
		if t.SNMPCollectionErrorType == "" {
			st.Succeeded++
		} else {
			st.Errors[t.SNMPCollectionErrorType]++
		}
	}
	return st, nil
}

// CollectionMetrics reads each device's collection duration and slowest command (an empty snapshotID means the latest processed).
func (s *Session) CollectionMetrics(ctx context.Context, networkID, snapshotID string) (*ports.SnapshotCollectionMetrics, error) {
	m, _, err := s.Client.Snapshots.CollectionMetrics(ctx, networkID, snapshotID)
	if err == nil && m != nil {
		s.Annotate(intp(len(m.Devices)), false)
	}
	return m, err
}

// SnapshotLog reads up to maxBytes of a snapshot's collection log (one device's when device is set). truncated says there was more.
func (s *Session) SnapshotLog(ctx context.Context, snapshotID, device, level string, maxBytes int64) (text string, truncated bool, err error) {
	var b strings.Builder
	_, truncated, _, err = s.Client.Snapshots.Logs(ctx, snapshotID, ports.SnapshotLogOptions{DeviceName: device, Level: level}, maxBytes, &b)
	return b.String(), truncated, err
}

const (
	logScanTail  = 20
	logScanMarks = 5
)

type logScanner struct {
	headMax int64
	scan    *LogScan
	head    strings.Builder
	partial strings.Builder
}

func (w *logScanner) Write(p []byte) (int, error) {
	if int64(w.head.Len()) < w.headMax {
		room := int(w.headMax) - w.head.Len()
		if len(p) <= room {
			w.head.Write(p)
		} else {
			w.head.Write(p[:room])
			w.scan.HeadTruncated = true
		}
	} else {
		w.scan.HeadTruncated = true
	}
	for _, c := range p {
		if c != '\n' {
			w.partial.WriteByte(c)
			continue
		}
		w.line(w.partial.String())
		w.partial.Reset()
	}
	return len(p), nil
}

func (w *logScanner) line(l string) {
	l = strings.TrimRight(l, "\r")
	if l == "" {
		return
	}
	sc := w.scan
	sc.Lines++
	if sc.First == "" {
		sc.First = l
	}
	sc.Last = l
	if len(sc.Tail) == logScanTail {
		sc.Tail = sc.Tail[1:]
	}
	sc.Tail = append(sc.Tail, l)
	if strings.Contains(strings.ToLower(l), "list of forbidden commands") {
		sc.BlockedCount++
		if len(sc.Blocked) < logScanMarks {
			sc.Blocked = append(sc.Blocked, l)
		}
	}
	if len(sc.Marks) < logScanMarks {
		if low := strings.ToLower(l); strings.Contains(low, "cancel") || strings.Contains(low, "timed out") || strings.Contains(low, "timeout") {
			sc.Marks = append(sc.Marks, l)
		}
	}
}

// SnapshotLogScan reads a device's whole collection log (up to scanBytes) in one pass, keeping the first headBytes of it as text and the summary of all of it.
func (s *Session) SnapshotLogScan(ctx context.Context, snapshotID, device, level string, headBytes, scanBytes int64) (*LogScan, error) {
	sc := &LogScan{}
	w := &logScanner{headMax: headBytes, scan: sc}
	_, truncated, _, err := s.Client.Snapshots.Logs(ctx, snapshotID, ports.SnapshotLogOptions{DeviceName: device, Level: level}, scanBytes, w)
	if err != nil {
		return nil, err
	}
	if w.partial.Len() > 0 {
		w.line(w.partial.String())
	}
	sc.Head, sc.StreamCut = w.head.String(), truncated
	return sc, nil
}

// DeviceTestStatuses lists a network's classic devices with their last connectivity test (configured type, discovered type, controllers).
func (s *Session) DeviceTestStatuses(ctx context.Context, networkID string) ([]ports.SourceTestStatus, error) {
	l, _, err := s.Client.ClassicDevices.ListTestStatuses(ctx, networkID)
	return l, err
}

// DeviceConnTypes lists Forward's device connection types (GET /api/deviceConnTypes?for=ui) with their vendor, source type and related types.
func (s *Session) DeviceConnTypes(ctx context.Context) ([]ports.ConnTypeInfo, error) {
	l, _, err := s.Client.ClassicDevices.ConnTypes(ctx)
	return l, err
}
