package agents

import "github.com/QuantumNous/astrlink/desktop/internal/darwin"

func opensLinks(scheme string) bool { return darwin.OpensLinks(scheme) }
