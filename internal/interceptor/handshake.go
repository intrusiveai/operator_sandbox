package interceptor

// HandshakeRecord is Interceptor's evidence of one connection attempt, mirrored
// from its internal/tlsprofile/record.go. It states what happened, including for
// attempts that failed, and draws no conclusion. Interceptor's record_version
// covers the field set and omission rules.
type HandshakeRecord struct {
	RecordVersion          int                    `json:"record_version"`
	Interface              string                 `json:"interface,omitempty"`
	Role                   string                 `json:"role"`
	Protocol               string                 `json:"protocol"`
	EncryptionStart        string                 `json:"encryption_start"`
	ConnectionID           string                 `json:"connection_id"`
	Level                  string                 `json:"level"`
	LevelSource            string                 `json:"level_source,omitempty"`
	Offered                *HandshakeOffer        `json:"offered,omitempty"`
	Outcome                string                 `json:"outcome"`
	Negotiated             *HandshakeNegotiated   `json:"negotiated,omitempty"`
	PresentedByInterceptor string                 `json:"presented_by_interceptor,omitempty"`
	PresentedByApplication *HandshakeCertificates `json:"presented_by_application,omitempty"`
	Failure                *HandshakeFailure      `json:"failure,omitempty"`
	Operation              string                 `json:"operation,omitempty"`
	OperationID            string                 `json:"operation_id,omitempty"`
}

// HandshakeOffer is what the application's client hello offered. A value outside
// the native catalog is its registry number, for example 0x001e.
type HandshakeOffer struct {
	Versions         []string `json:"versions,omitempty"`
	KeyExchanges     []string `json:"key_exchanges,omitempty"`
	KeyShares        []string `json:"key_shares,omitempty"`
	CipherSuites     []string `json:"cipher_suites,omitempty"`
	SignatureSchemes []string `json:"signature_schemes,omitempty"`
	ALPN             []string `json:"alpn,omitempty"`
	ServerName       string   `json:"server_name,omitempty"`
}
type HandshakeNegotiated struct {
	Version     string `json:"version"`
	KeyExchange string `json:"key_exchange"`
	CipherSuite string `json:"cipher_suite"`
	HelloRetry  bool   `json:"hello_retry"`
	ALPN        string `json:"alpn,omitempty"`
}
type HandshakeCertificates struct {
	Certificates []HandshakeCertificate `json:"certificates"`
	Verified     bool                   `json:"verified"`
}
type HandshakeCertificate struct {
	Subject            string `json:"subject"`
	PublicKeyAlgorithm string `json:"public_key_algorithm"`
	SignatureAlgorithm string `json:"signature_algorithm"`
	SHA256             string `json:"sha256"`
}

// HandshakeFailure keeps the native engine's own text in Detail. Category is a
// description of how the handshake ended, not whether that ending is acceptable.
type HandshakeFailure struct {
	Category string          `json:"category"`
	Origin   string          `json:"origin"`
	Alert    *HandshakeAlert `json:"alert,omitempty"`
	Detail   string          `json:"detail"`
}
type HandshakeAlert struct {
	Code        int    `json:"code"`
	Description string `json:"description"`
}

// ProbeRequest asks for one handshake with one declared application listener. An
// empty Level means the listener's default. No address is ever accepted.
type ProbeRequest struct {
	Listener string `json:"listener"`
	Level    string `json:"level,omitempty"`
}

// ProbeResult is a completed probe. A handshake that failed is still a result.
type ProbeResult struct {
	Record         HandshakeRecord `json:"record"`
	ProbesConsumed int64           `json:"probes_consumed"`
	MaximumProbes  int64           `json:"maximum_probes"`
}
