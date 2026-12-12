package sqlite

// The local relay catalog contains private command arguments and environment
// overrides. Bind its envelope to this purpose with the existing secrets key.
func (store *Store) SealACPConfig(data []byte) ([]byte, error) {
	return store.keys.sealColumn("acp_relay_config", "local", data)
}

func (store *Store) OpenACPConfig(data []byte) ([]byte, error) {
	return store.keys.openColumn("acp_relay_config", "local", data)
}
