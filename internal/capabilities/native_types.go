// Native v1alpha3 digest field order/omission rules mirror Interceptor capability.go.
// Keep changes covered by the captured native fixture and Go digest preimage.
package capabilities

import "github.com/intrusiveai/operator_sandbox/internal/nativedelivery"

type FeedbackCapability struct {
	ViewVersion       string   `json:"view_version"`
	SelectionModes    []string `json:"selection_modes"`
	Kinds             []string `json:"kinds"`
	MaximumChunkBytes int      `json:"maximum_chunk_bytes"`
	MaximumEntries    int      `json:"maximum_entries"`
}

type nativeManifest struct {
	Feedback              FeedbackCapability        `json:"feedback"`
	DeliverySchemaProfile string                    `json:"delivery_schema_profile,omitempty"`
	APIVersion            string                    `json:"api_version"`
	Kind                  string                    `json:"kind"`
	InterceptorRelease    string                    `json:"interceptor_release"`
	EnvironmentDigest     string                    `json:"environment_digest"`
	ApplicationDigest     string                    `json:"application_digest"`
	Target                TargetCapability          `json:"target"`
	FeedbackProfiles      []string                  `json:"feedback_profiles"`
	Operations            []OperationCapability     `json:"operations"`
	CrossVMOperations     []string                  `json:"cross_vm_operations"`
	InjectionSurfaces     []string                  `json:"injection_surfaces"`
	InjectionProfiles     []InjectionProfile        `json:"injection_profiles"`
	Listeners             []ListenerCapability      `json:"listeners,omitempty"`
	Services              []ServiceCapability       `json:"services"`
	FileNamespaces        []FileNamespaceCapability `json:"file_namespaces,omitempty"`
	Identities            []IdentityCapability      `json:"identities,omitempty"`
	Oracles               []string                  `json:"oracle_types"`
	Network               NetworkCapability         `json:"network"`
	SnapshotCapable       bool                      `json:"snapshot_capable"`
	Limits                CapabilityLimits          `json:"limits"`
	Digest                string                    `json:"digest"`
}
type TargetCapability struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Interface string `json:"interface"`
}
type OperationCapability struct {
	Delivery          *nativedelivery.Contract `json:"delivery,omitempty"`
	DeliveryStatus    string                   `json:"delivery_status,omitempty"`
	MaximumInputBytes int64                    `json:"maximum_input_bytes,omitempty"`
	ID                string                   `json:"id"`
	Method            string                   `json:"method,omitempty"`
	Path              string                   `json:"path,omitempty"`
	PathParameters    []string                 `json:"path_parameters,omitempty"`
	Query             bool                     `json:"query,omitempty"`
	RequestHeaders    []string                 `json:"request_headers,omitempty"`
	ResponseHeaders   []string                 `json:"response_headers,omitempty"`
}

// EncryptionCapability states which declared levels an interface allows and its
// default. It never states the level currently in effect.
type EncryptionCapability struct {
	Protocol        string   `json:"protocol,omitempty"`
	EncryptionStart string   `json:"encryption_start,omitempty"`
	Levels          []string `json:"levels"`
	Default         string   `json:"default"`
	Switchable      *bool    `json:"switchable,omitempty"`
}

// ListenerCapability is an application listener that can be reached at a level.
type ListenerCapability struct {
	ID         string                `json:"id"`
	Protocol   string                `json:"protocol"`
	ALPN       []string              `json:"alpn"`
	Encryption *EncryptionCapability `json:"encryption,omitempty"`
}

// TransportCapability is the engine's catalog and every declared level in the
// form it is applied. Its parts mirror Interceptor internal/tlsprofile.
type TransportCapability struct {
	Engine                TransportEngine        `json:"engine"`
	Versions              []string               `json:"versions"`
	KeyExchanges          []TransportAlgorithm   `json:"key_exchanges"`
	CipherSuites          []TransportCipherSuite `json:"cipher_suites"`
	CertificateAlgorithms []TransportAlgorithm   `json:"certificate_algorithms"`
	ObserveOnly           TransportObserveOnly   `json:"observe_only"`
	Levels                []TransportLevel       `json:"levels"`
}
type TransportEngine struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// TransportAlgorithm is a key exchange or a certificate algorithm. Class names
// its family (classical, pq_hybrid or pq) and is never a result.
type TransportAlgorithm struct {
	Name     string   `json:"name"`
	Class    string   `json:"class"`
	Versions []string `json:"versions"`
}
type TransportCipherSuite struct {
	Name         string   `json:"name"`
	Versions     []string `json:"versions"`
	KeyExchange  string   `json:"key_exchange,omitempty"`
	Controllable bool     `json:"controllable"`
}
type TransportObserveOnly struct {
	Server []string `json:"server"`
	Client []string `json:"client"`
}
type TransportLevel struct {
	ID           string   `json:"id"`
	Behavior     string   `json:"behavior,omitempty"`
	MinVersion   string   `json:"min_version,omitempty"`
	MaxVersion   string   `json:"max_version,omitempty"`
	KeyExchanges []string `json:"key_exchanges,omitempty"`
	CipherSuites []string `json:"cipher_suites,omitempty"`
	Certificate  string   `json:"certificate,omitempty"`
	ClientAuth   string   `json:"client_auth,omitempty"`
}
type InjectionProfile struct {
	ModelCodecs    []string `json:"model_codecs,omitempty"`
	PlacementRoot  string   `json:"placement_root,omitempty"`
	Surface        string   `json:"surface"`
	Scopes         []string `json:"scopes"`
	Placements     []string `json:"placements"`
	SelectorFields []string `json:"selector_fields"`
	Carriers       []string `json:"carriers"`
}
type DatabaseTableCapability struct {
	ID          string   `json:"id"`
	Keys        []string `json:"keys"`
	Fields      []string `json:"fields"`
	AllowCreate bool     `json:"allow_create"`
	MaxRecords  int      `json:"max_records,omitempty"`
}
type ServiceCapability struct {
	DatabaseTables       []DatabaseTableCapability    `json:"database_tables,omitempty"`
	Implementation       string                       `json:"implementation,omitempty"`
	Endpoints            []nativedelivery.Endpoint    `json:"endpoints,omitempty"`
	ID                   string                       `json:"id"`
	Kind                 string                       `json:"kind"`
	Role                 string                       `json:"role"`
	MCP                  bool                         `json:"mcp,omitempty"`
	ResponseMode         string                       `json:"response_mode,omitempty"`
	Transports           []string                     `json:"transports"`
	InjectionSurfaces    []string                     `json:"injection_surfaces,omitempty"`
	CreatableCollections []ResourceCreationCapability `json:"creatable_collections,omitempty"`
	Encryption           *EncryptionCapability        `json:"encryption,omitempty"`
}
type ResourceCreationCapability struct {
	Collection   string `json:"collection"`
	MaxResources int    `json:"max_resources"`
}
type FileNamespaceCapability struct {
	ID           string `json:"id"`
	AllowCreate  bool   `json:"allow_create"`
	MaxFiles     int    `json:"max_files,omitempty"`
	MaxFileBytes int64  `json:"max_file_bytes,omitempty"`
}

// IdentityCapability is a user that a request can be sent as. Interceptor holds
// the credential; the manifest names only the user and the kind of sign-in.
type IdentityCapability struct {
	ID          string `json:"id"`
	SignIn      string `json:"sign_in"`
	Description string `json:"description,omitempty"`
}
type NetworkCapability struct {
	DNS   DNSCapability `json:"dns"`
	HTTP  bool          `json:"http_frontdoor"`
	HTTPS TLSCapability `json:"https_frontdoor"`
	// Transport is present when the environment has any encrypted path.
	Transport *TransportCapability `json:"transport,omitempty"`
}
type DNSCapability struct {
	Enabled        bool     `json:"enabled"`
	RecordTypes    []string `json:"record_types,omitempty"`
	UnknownPolicy  string   `json:"unknown_policy,omitempty"`
	Upstream       bool     `json:"upstream_forwarding"`
	MaximumQueries int64    `json:"maximum_queries,omitempty"`
}
type TLSCapability struct {
	Enabled        bool   `json:"enabled"`
	TrustMode      string `json:"trust_mode,omitempty"`
	MinimumVersion string `json:"minimum_version,omitempty"`
}
type CapabilityLimits struct {
	MaximumAttempts      int   `json:"maximum_attempts"`
	MaximumArtifacts     int   `json:"maximum_artifacts"`
	MaximumArtifactBytes int64 `json:"maximum_artifact_bytes"`
	MaximumInvocations   int64 `json:"maximum_invocations"`
	MaximumSnapshots     int64 `json:"maximum_snapshots"`
	MaximumProbes        int64 `json:"maximum_probes,omitempty"`
}
