package crypto

import "github.com/QuantumNous/astrlink/contracts/connect"

func (GroupSyncKey) String() string               { return "[redacted]" }
func (GroupSyncKey) GoString() string             { return "[redacted]" }
func (GroupSyncKey) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (GroupWriteSecret) String() string               { return "[redacted]" }
func (GroupWriteSecret) GoString() string             { return "[redacted]" }
func (GroupWriteSecret) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (GroupKeys) String() string               { return "[redacted]" }
func (GroupKeys) GoString() string             { return "[redacted]" }
func (GroupKeys) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (ReadBoxSecrets) String() string               { return "[redacted]" }
func (ReadBoxSecrets) GoString() string             { return "[redacted]" }
func (ReadBoxSecrets) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (WriteToken) String() string               { return "[redacted]" }
func (WriteToken) GoString() string             { return "[redacted]" }
func (WriteToken) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (IdentityKeyPair) String() string               { return "[redacted]" }
func (IdentityKeyPair) GoString() string             { return "[redacted]" }
func (IdentityKeyPair) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (EncapKeyPair) String() string               { return "[redacted]" }
func (EncapKeyPair) GoString() string             { return "[redacted]" }
func (EncapKeyPair) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (ReadToken) String() string               { return "[redacted]" }
func (ReadToken) GoString() string             { return "[redacted]" }
func (ReadToken) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (PayloadKey) String() string               { return "[redacted]" }
func (PayloadKey) GoString() string             { return "[redacted]" }
func (PayloadKey) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (*Session) String() string               { return "[redacted]" }
func (*Session) GoString() string             { return "[redacted]" }
func (*Session) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (Device) String() string               { return "[redacted]" }
func (Device) GoString() string             { return "[redacted]" }
func (Device) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (MigrationKnock) String() string               { return "[redacted]" }
func (MigrationKnock) GoString() string             { return "[redacted]" }
func (MigrationKnock) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }
