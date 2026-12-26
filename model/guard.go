package model

import (
	"errors"
	"strings"
)

// ErrGuardRefused is the error a guard (Config.ReadOnly or Config.AllowNetworks) returns for a request it stops before it leaves the process.
var ErrGuardRefused = errors.New("refused by this session's guard")

// IDKind says whether a parameter or JSON key names network ids or snapshot ids: any name ending in networkId(s) or snapshotId(s), in any case and
// with or without _ or - (networkId, targetNetworkId, network_ids, baseSnapshotId, targetBaseSnapshotId, snapshotIds), and the diff spellings
// snapshotAId and snapshotBId. Other keys hold no id the guard has to check.
func IDKind(key string) string {
	k := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
	switch {
	case strings.HasSuffix(k, "networkid"), strings.HasSuffix(k, "networkids"):
		return "network"
	case strings.HasSuffix(k, "snapshotid"), strings.HasSuffix(k, "snapshotids"), k == "snapshotaid", k == "snapshotbid":
		return "snapshot"
	}
	return ""
}
