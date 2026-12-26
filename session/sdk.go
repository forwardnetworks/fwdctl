package session

import (
	"github.com/forwardnetworks/forward-go-sdk/domain"
	"github.com/forwardnetworks/forward-go-sdk/domain/perfpayload"
)

// The SDK values that the SDK's own ports package does not name: an adapter may not import the SDK's domain packages, so the port names them.
type (
	OrganizationPropertyCatalog = domain.OrganizationPropertyCatalog
	BGPReadiness                = domain.BGPReadiness
	PerformanceReadiness        = domain.PerformanceReadiness
	PerformancePayload          = perfpayload.Payload
)
