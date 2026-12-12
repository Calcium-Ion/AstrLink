package clientconfig

import "github.com/QuantumNous/astrlink/core/clientcatalog"

// The clients the dialog lists: the ones AstrLink writes, and the ones it
// can only explain. Icons and copy stay in the frontend, keyed by id.

// Kind is how AstrLink reaches a client.
type Kind string

const (
	// KindFile clients have their config files written by AstrLink.
	KindFile Kind = "file"
	// KindPaste clients have their config files written, with a token the
	// user pastes into the client once.
	KindPaste Kind = "paste"
	// KindLink clients take the client's own import link.
	KindLink Kind = "link"
	// KindGuide clients are told what to fill in, for the user to type.
	KindGuide Kind = "guide"
	// KindUnsupported clients cannot reach the local gateway.
	KindUnsupported Kind = "unsupported"
)

// CatalogEntry is one client the dialog lists.
type CatalogEntry struct {
	ID string `json:"id"`
	// Name is the product name, never translated.
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	// Targets are the write targets of a client with several; empty for
	// one.
	Targets []string `json:"targets"`
	// Protocols are the gateway protocols the client can be written or
	// filled with, preferred first.
	Protocols []string `json:"protocols"`
	// List reports whether the client switches among a written list of
	// models.
	List bool `json:"list"`
}

// ClientCatalog is every client the dialog lists.
type ClientCatalog struct {
	Clients []CatalogEntry `json:"clients"`
}

// CatalogOf lists token setup capabilities in catalog order. File writers
// supply their protocols and targets because these depend on the file format.
func CatalogOf() ClientCatalog {
	var catalog ClientCatalog
	for client := range clientcatalog.All() {
		if client.Token == nil {
			continue
		}
		entry := CatalogEntry{ID: client.ID, Name: client.Name, Kind: Kind(client.Token.Kind), Targets: []string{}, Protocols: append([]string{}, client.Token.Protocols...)}
		if writer, ok := writers[client.ID]; ok {
			entry.Targets = append(entry.Targets, writer.Targets()...)
			entry.Protocols = writer.Protocols()
			entry.List = writer.ListsModels()
		} else if entry.Kind == KindFile || entry.Kind == KindPaste {
			continue
		}
		catalog.Clients = append(catalog.Clients, entry)
	}
	return catalog
}

// Installed lists the link clients installed on this computer: those
// whose links opens says the OS opens. The dialog lists them among the
// installed ones.
func Installed(opens func(scheme string) bool) []string {
	installed := []string{}
	for _, link := range links {
		if opens(link.scheme) {
			installed = append(installed, link.id)
		}
	}
	return installed
}
