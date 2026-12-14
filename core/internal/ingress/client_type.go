package ingress

import (
	"net/http"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
	"github.com/QuantumNous/astrlink/core/contract"
)

func detectClientType(headers http.Header) contract.ClientType {
	return clientcatalog.DetectRequest(headers)
}

func detectClientHostFromHeaders(headers http.Header) contract.ClientHost {
	return clientcatalog.DetectRequestHost(headers)
}
