// Package controlapi implements the bootstrap surface and authenticated local
// configuration operations. Bootstrap reads remain unauthenticated; state and
// credential operations are registered only when explicit dependencies and a
// per-start control token are supplied.
package controlapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accesstoken"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
	"github.com/QuantumNous/astrlink/core/internal/privacy"
	"github.com/QuantumNous/astrlink/core/internal/relaykitbridge"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/subscription"
)

const (
	HealthPath                   = "/control/v1/health"
	VersionPath                  = "/control/v1/version"
	CapabilitiesPath             = "/control/v1/capabilities"
	ShutdownPath                 = "/control/v1/shutdown"
	ServicesPath                 = "/control/v1/services"
	ServiceModelProbesPath       = "/control/v1/service-model-probes"
	RoutesPath                   = "/control/v1/routes"
	RecoveryPathsPath            = "/control/v1/recovery-paths"
	AccessTokensPath             = "/control/v1/access-tokens"
	PoliciesPath                 = "/control/v1/policies"
	PolicyDryRunPath             = PoliciesPath + "/" + string(contract.DefaultPrivacyPolicyID) + "/dry-run"
	PrivacyRegexBuiltinRulesPath = "/control/v1/privacy/regex-builtin-rules"
	PrivacyModelCatalogPath      = "/control/v1/privacy-model-catalog"
	PrivacyModelReleasesPath     = PrivacyModelCatalogPath + "/releases"
	PrivacyModelsPath            = "/control/v1/privacy-models"
	PrivacyModelProbePath        = PrivacyModelsPath + "/probe"
	PrivacyModelLocalProbePath   = PrivacyModelsPath + "/local/probe"
)

type Dependencies struct {
	// Admission is shared with inference and storage in desktop Core only.
	Admission    *drain.Gate
	PendingTasks func(context.Context) (int, error)
	// ACPRelay manages local agent processes. Only desktop operators can use it.
	ACPRelay           http.HandlerFunc
	BuiltinToolTester  BuiltinToolTester
	PricingStore       PricingStore
	PricingManager     *pricing.Manager
	ModelResolver      endpoint.Resolver
	ServiceStore       storage.ServiceStore
	AccessTokenManager AccessTokenManager
	PolicyStore        storage.PolicyStore
	PrivacyModels      PrivacyModelRegistry
	PrivacyFilter      privacy.Filter
	PolicyChanged      func(contract.Policy)
	RequestRecords     storage.RequestRecordStore
	AuditSettings      storage.AuditSettingsStore
	AuditKeys          storage.AuditKeyStore
	AuditBlobs         storage.AuditBlobStore
	// ContextTexts reads what a captured request body carried as text: the
	// gateway's own reading of request context. Optional; without it the
	// route is not found.
	ContextTexts func(contract.ProtocolID, []byte) contract.RequestContextTexts
	// PrivacyWarnings is the feed of requests the warn action let through.
	// Optional; without it the route is not registered.
	PrivacyWarnings PrivacyWarningFeed
	// ModelPreparation reports how the policy's model is being made ready
	// on this device. Optional; without it no installation reports one.
	ModelPreparation func(contract.PrivacyModelID) *contract.PrivacyModelPreparation
	// RawVault guards raw audit parts. Nil until raw sealing is set up
	// by the runtime; see RawVault.
	RawVault RawVault
	// LocalData reports saved data this device cannot decrypt. Optional.
	LocalData storage.LocalDataStore
	// ClientIdentities reports learned client identity versions. Optional.
	ClientIdentities ClientIdentityReporter
	Subscriptions    *subscription.Manager
	// ClaudeCLI reports and installs the CLI official Claude accounts run.
	// Optional; without it the routes are not registered.
	ClaudeCLI ClaudeCLI
	// RateLimits releases gateway cooldowns when subscription risk is cleared.
	// Supply the same resolver used by ingress. Optional.
	RateLimits RateLimitReleaser
	// ServicePackages lists service packages. Supply the same resolver used
	// by ingress. Optional; without it the route reports 503.
	ServicePackages ServicePackageLister
	// CodingPlans reads first-party plan quotas for API-key coding plan
	// services (Kimi, GLM, MiniMax, OpenCode Go). Optional.
	CodingPlans      CodingPlanUsage
	ServiceModels    ServiceModelProber
	ServiceTester    ServiceTester
	AutoClassifiers  AutoClassifierRegistry
	AutoClassifier   AutoClassifier
	ControlToken     string
	ObserverToken    string
	NewServiceID     func() (contract.ServiceID, error)
	ConversionEngine relaykitbridge.ConversionEngine
	Shutdown         context.CancelFunc
	// ConsoleSessions is set by the server edition, whose web console signs
	// in with the raw password. See ConsoleSessions.
	ConsoleSessions ConsoleSessions
	// Sync is the configuration engine. Optional; without it the sync surface
	// reports 503.
	Sync        SyncManager
	ConnectSync ConnectSyncManager
	// Plugins and PluginStore serve the plugin page. Optional; without them
	// the plugin routes report 503.
	Plugins     PluginRegistry
	PluginStore storage.PluginStore
	// Metadata and MetadataStore serve the request attributes. Optional;
	// without them the metadata routes report 503.
	Metadata      MetadataRegistry
	MetadataStore storage.MetadataStore
	// PluginHost serves the settings of every plugin and the plugins' part
	// in each session. Optional; without it those routes report 503.
	PluginHost PluginHost
	// PluginInstaller installs plugins from source. Optional; without it
	// those routes report 503.
	PluginInstaller PluginInstaller
	// PluginTasks are the tasks of task plugins. Optional; without it the
	// plugin page lists none.
	PluginTasks PluginTasks
}

// RateLimitReleaser restores a service after an operator clears its risk.
type RateLimitReleaser interface {
	ReleaseRateLimits(contract.ServiceID)
}

// ServiceKeyPoolInspector is optionally satisfied by *endpoint.StoreResolver
// to inspect and release per-key cooldowns and in-memory suspensions.
type ServiceKeyPoolInspector interface {
	ReleaseKeyRateLimits(contract.ServiceID, string)
	ServiceKeyCooldowns(contract.ServiceID) map[string]time.Time
}

// CodingPlanUsage is satisfied by *codingplan.Fetcher.
type CodingPlanUsage interface {
	Usage(context.Context, contract.Service) (contract.SubscriptionUsage, error)
	Refresh(context.Context, contract.Service) (contract.SubscriptionUsage, error)
}

type AccessTokenManager interface {
	List(context.Context) ([]accesstoken.Token, error)
	Create(context.Context, string, ...contract.AccessTokenServices) (accesstoken.CreatedToken, error)
	Update(context.Context, contract.AccessTokenID, string, contract.AccessTokenServices) (accesstoken.Token, error)
	Reveal(context.Context, contract.AccessTokenID) (string, error)
	Delete(context.Context, contract.AccessTokenID) error
}

type PrivacyModelRegistry interface {
	Catalog() contract.PrivacyModelCatalogResponse
	CatalogReleases(context.Context, bool) (contract.PrivacyModelCatalogResponse, error)
	Probe(context.Context, contract.PrivacyModelProbeRequest) (contract.PrivacyModelProbeResponse, error)
	ProbeLocal(context.Context, contract.PrivacyModelLocalProbeRequest) (contract.PrivacyModelProbeResponse, error)
	ListInstallations() []contract.PrivacyModelInstallation
	GetInstallation(contract.PrivacyModelID) (contract.PrivacyModelInstallation, error)
	Install(context.Context, contract.PrivacyModelInstallRequest) (contract.PrivacyModelInstallation, error)
	PauseInstallation(context.Context, contract.PrivacyModelID) (contract.PrivacyModelInstallation, error)
	ResumeInstallation(context.Context, contract.PrivacyModelID) (contract.PrivacyModelInstallation, error)
	DeleteInstallation(context.Context, contract.PrivacyModelID) error
	ReadyInstallation(contract.PrivacyModelID) (contract.ReadyPrivacyModelInstallation, bool)
}

type Handler struct {
	admission         *drain.Gate
	builtinToolTester BuiltinToolTester
	pricingStore      PricingStore
	pricingManager    *pricing.Manager
	modelResolver     endpoint.Resolver
	routingSettings   storage.RoutingSettingsStore
	routingSettingsMu sync.Mutex
	version           contract.VersionResponse
	capabilities      contract.CapabilitiesResponse
	serviceStore      storage.ServiceStore
	accessTokens      AccessTokenManager
	policyStore       storage.PolicyStore
	privacyModels     PrivacyModelRegistry
	privacyFilter     privacy.Filter
	privacyWarnings   PrivacyWarningFeed
	policyChanged     func(contract.Policy)
	preparation       func(contract.PrivacyModelID) *contract.PrivacyModelPreparation
	requestRecords    storage.RequestRecordStore
	auditSettings     storage.AuditSettingsStore
	auditKeys         storage.AuditKeyStore
	auditBlobs        storage.AuditBlobStore
	contextTexts      func(contract.ProtocolID, []byte) contract.RequestContextTexts
	rawVault          RawVault
	rawGrants         *rawGrantManager
	localData         storage.LocalDataStore
	clientIdentities  ClientIdentityReporter
	subscriptions     *subscription.Manager
	claudeCLI         ClaudeCLI
	rateLimits        RateLimitReleaser
	servicePackages   ServicePackageLister
	codingPlans       CodingPlanUsage
	serviceModels     ServiceModelProber
	serviceTester     ServiceTester
	autoClassifiers   AutoClassifierRegistry
	autoClassifier    AutoClassifier
	controlToken      []byte
	observerToken     []byte
	newServiceID      func() (contract.ServiceID, error)
	mux               *http.ServeMux
	privacyMu         sync.Mutex
	shutdown          context.CancelFunc
	observers         *observerTracker
	consoleSessions   ConsoleSessions
	syncManager       SyncManager
	plugins           PluginRegistry
	pluginStore       storage.PluginStore
	pluginHost        PluginHost
	pluginInstaller   PluginInstaller
	pluginTaskEngine  PluginTasks
	pluginsMu         sync.Mutex
	// pluginTests are the last connection test of each plugin.
	pluginTestsMu sync.Mutex
	pluginTests   map[string]contract.PluginLastTest
	metadata      MetadataRegistry
	metadataStore storage.MetadataStore
	// repoStars are the stars of the GitHub repositories plugins credit.
	repoStars *repoStars
}

func New(version contract.VersionResponse) *Handler {
	handler, err := newHandler(version, Dependencies{})
	if err != nil {
		panic(err)
	}
	return handler
}

func NewWithDependencies(version contract.VersionResponse, dependencies Dependencies) (*Handler, error) {
	if dependencies.ServiceStore == nil {
		return nil, fmt.Errorf("service store is required")
	}
	if len(dependencies.ControlToken) < 16 {
		return nil, fmt.Errorf("control token must contain at least 16 bytes")
	}
	if dependencies.ObserverToken != "" {
		if len(dependencies.ObserverToken) < 16 {
			return nil, fmt.Errorf("observer token must contain at least 16 bytes")
		}
		if dependencies.ObserverToken == dependencies.ControlToken {
			return nil, fmt.Errorf("observer token must differ from the control token")
		}
	}
	return newHandler(version, dependencies)
}

func newHandler(version contract.VersionResponse, dependencies Dependencies) (*Handler, error) {
	capabilities := contract.DefaultCapabilitiesResponse()
	if dependencies.ConversionEngine != nil {
		capabilities.ConversionEngine = relaykitbridge.Descriptor(dependencies.ConversionEngine)
	}
	routingSettings, _ := dependencies.ServiceStore.(storage.RoutingSettingsStore)
	if dependencies.ModelResolver == nil && dependencies.ServiceStore != nil {
		resolver, err := endpoint.NewStoreResolver(dependencies.ServiceStore)
		if err != nil {
			return nil, err
		}
		if dependencies.ConversionEngine != nil {
			resolver.WithRuntimeProfile(contract.RuntimeProfile{RelayKitAvailable: true, Edges: dependencies.ConversionEngine.Edges()})
		}
		dependencies.ModelResolver = resolver
	}
	handler := &Handler{
		modelResolver:     dependencies.ModelResolver,
		builtinToolTester: dependencies.BuiltinToolTester,
		clientIdentities:  dependencies.ClientIdentities,
		pricingStore:      dependencies.PricingStore, pricingManager: dependencies.PricingManager,
		routingSettings:  routingSettings,
		version:          version,
		capabilities:     capabilities,
		serviceStore:     dependencies.ServiceStore,
		accessTokens:     dependencies.AccessTokenManager,
		policyStore:      dependencies.PolicyStore,
		privacyModels:    dependencies.PrivacyModels,
		privacyFilter:    dependencies.PrivacyFilter,
		privacyWarnings:  dependencies.PrivacyWarnings,
		policyChanged:    dependencies.PolicyChanged,
		preparation:      dependencies.ModelPreparation,
		requestRecords:   dependencies.RequestRecords,
		auditSettings:    dependencies.AuditSettings,
		auditKeys:        dependencies.AuditKeys,
		auditBlobs:       dependencies.AuditBlobs,
		contextTexts:     dependencies.ContextTexts,
		rawVault:         dependencies.RawVault,
		rawGrants:        newRawGrantManager(),
		localData:        dependencies.LocalData,
		subscriptions:    dependencies.Subscriptions,
		claudeCLI:        dependencies.ClaudeCLI,
		rateLimits:       dependencies.RateLimits,
		servicePackages:  dependencies.ServicePackages,
		codingPlans:      dependencies.CodingPlans,
		serviceModels:    dependencies.ServiceModels,
		serviceTester:    dependencies.ServiceTester,
		autoClassifiers:  dependencies.AutoClassifiers,
		autoClassifier:   dependencies.AutoClassifier,
		controlToken:     []byte(dependencies.ControlToken),
		observerToken:    []byte(dependencies.ObserverToken),
		newServiceID:     dependencies.NewServiceID,
		shutdown:         dependencies.Shutdown,
		consoleSessions:  dependencies.ConsoleSessions,
		syncManager:      dependencies.Sync,
		plugins:          dependencies.Plugins,
		pluginStore:      dependencies.PluginStore,
		pluginHost:       dependencies.PluginHost,
		pluginInstaller:  dependencies.PluginInstaller,
		pluginTaskEngine: dependencies.PluginTasks,
		metadata:         dependencies.Metadata,
		metadataStore:    dependencies.MetadataStore,
		repoStars:        newRepoStars(githubAPIBaseURL),
		mux:              http.NewServeMux(),
		observers:        newObserverTracker(),
	}
	if dependencies.Admission != nil && handler.consoleSessions == nil && len(handler.controlToken) != 0 {
		handler.admission = dependencies.Admission
		handler.rawGrants.pendingExpired = handler.admission.Activity
		handler.registerDrainRoutes(dependencies.PendingTasks)
	}
	if len(handler.controlToken) != 0 {
		handler.registerConnectSyncRoutes(dependencies.ConnectSync)
	}
	handler.observers.pending = handler.rawGrants.pendingCount
	handler.observers.active = handler.rawGrants.activeCount
	handler.observers.passwordRequired = handler.rawPasswordRequired
	handler.mux.HandleFunc(ObserversPath, handler.authenticated(handler.getObservers, RoleObserver))
	if handler.privacyWarnings != nil {
		handler.mux.HandleFunc(PrivacyWarningsPath, handler.authenticated(handler.getPrivacyWarnings, RoleObserver))
	}
	handler.mux.HandleFunc(PricingPath+"/", handler.authenticated(handler.pricingResource, RoleObserver))
	handler.mux.HandleFunc(ModelMetadataPath, handler.authenticated(handler.getOnly(handler.getModelMetadata), RoleObserver))
	modelQueryRole := func(r *http.Request) Role {
		if r.Method == http.MethodPost {
			return RoleObserver
		}
		return RoleOperator
	}
	handler.mux.HandleFunc(ModelMetadataPath+"/resolve", handler.authenticatedBy(handler.resolveModelMetadata, modelQueryRole))
	handler.mux.HandleFunc(ModelMetadataPath+"/gemini-validated-rejections", handler.authenticatedBy(handler.resolveGeminiValidatedRejections, modelQueryRole))
	handler.mux.HandleFunc(BuiltinToolsPath, handler.authenticated(handler.builtinToolResource, RoleOperator))
	handler.mux.HandleFunc(PluginsPath, handler.authenticatedBy(handler.pluginsResource, pluginsRequiredRole))
	handler.mux.HandleFunc(PluginsPath+"/", handler.authenticatedBy(handler.pluginsResource, pluginsRequiredRole))
	handler.mux.HandleFunc(PluginHostPath, handler.authenticatedBy(handler.pluginHostResource, pluginHostRequiredRole))
	handler.mux.HandleFunc(MetadataAttributesPath, handler.authenticated(handler.metadataAttributesResource, RoleObserver))
	handler.mux.HandleFunc(MetadataAttributesPath+"/", handler.authenticated(handler.metadataAttributesResource, RoleObserver))
	handler.mux.HandleFunc(RoutingSettingsPath, handler.authenticated(handler.routingSettingsResource, RoleObserver))
	// Sync configuration names the remote and its credentials, and the
	// passphrase unlocks the package, so the surface is operator-only. The
	// route is always registered: without an engine it answers 503, which is
	// how the desktop tells "no sync in this build" from "wrong path".
	handler.mux.HandleFunc(SyncPath+"/", handler.authenticated(handler.syncResource, RoleOperator))
	handler.mux.HandleFunc(HealthPath, handler.getOnly(func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, contract.HealthResponse{Status: "ok"})
	}))
	handler.mux.HandleFunc(VersionPath, handler.getOnly(func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, handler.version)
	}))
	handler.mux.HandleFunc(CapabilitiesPath, handler.getOnly(func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, http.StatusOK, handler.capabilities)
	}))
	handler.mux.HandleFunc(NetworkAddressesPath, handler.authenticated(handler.getOnly(handler.getNetworkAddresses), RoleOperator))
	if handler.shutdown != nil {
		handler.mux.HandleFunc(ShutdownPath, handler.authenticated(func(writer http.ResponseWriter, request *http.Request) {
			if request.Method != http.MethodPost {
				writer.Header().Set("Allow", http.MethodPost)
				writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
				return
			}
			// An idle installer may have been suspended past its lease.
			// Check the precondition at the same gate as new admissions.
			var leaseID string
			if match := request.Header.Get("If-Match"); match != "" {
				if consoleSessionAuthenticated(request) || LocalSocketAuthenticated(request) {
					writeError(writer, http.StatusForbidden, "forbidden", "desktop host required")
					return
				}
				if len(match) < 3 || match[0] != '"' || match[len(match)-1] != '"' {
					writeError(writer, http.StatusPreconditionFailed, "lease_mismatch", "drain lease expired or does not match")
					return
				}
				leaseID = match[1 : len(match)-1]
			}
			if !handler.admission.CommitShutdown(leaseID) {
				writeError(writer, http.StatusPreconditionFailed, "lease_mismatch", "active drain lease required or does not match")
				return
			}
			writeJSON(writer, http.StatusAccepted, map[string]string{"status": "shutting_down"})
			go handler.shutdown()
		}, RoleOperator))
	}
	if handler.serviceStore != nil {
		if handler.newServiceID == nil {
			handler.newServiceID = randomServiceID
		}
		handler.registerServiceRoutes()
	}
	handler.registerClaudeCLIRoutes()
	if dependencies.ACPRelay != nil {
		handler.mux.HandleFunc("/control/v1/acp-relay", handler.authenticated(dependencies.ACPRelay, RoleOperator))
	}
	handler.mux.HandleFunc(ServiceOrderPath, handler.authenticated(handler.serviceOrderResource, RoleObserver))
	handler.mux.HandleFunc(ServicePackagesPath, handler.authenticated(handler.servicePackagesResource, RoleObserver))
	handler.mux.HandleFunc(ServicePackagesPath+"/", handler.authenticated(handler.servicePackagesResource, RoleObserver))
	for _, path := range []string{RoutesPath, RoutesPath + "/", RecoveryPathsPath, RecoveryPathsPath + "/", AutoClassifierPath, AutoClassifierPath + "/"} {
		handler.mux.HandleFunc(path, handler.authenticated(handler.retiredRouting, RoleObserver))
	}
	if handler.accessTokens != nil {
		handler.registerAccessTokenRoutes()
	}
	if handler.policyStore != nil {
		handler.registerPolicyRoutes()
	}
	if handler.policyStore != nil && handler.privacyModels != nil {
		handler.registerPrivacyModelsRoutes()
	}
	if handler.requestRecords != nil {
		handler.registerRequestRecordRoutes()
	}
	if handler.auditSettings != nil {
		handler.registerAuditSettingsRoutes()
	}
	if handler.requestRecords != nil && handler.auditBlobs != nil {
		handler.registerRawAccessRoutes()
		handler.registerRawSealingRoutes()
	}
	if handler.localData != nil {
		handler.registerLocalDataRoutes()
	}
	if handler.clientIdentities != nil {
		handler.registerClientIdentityRoutes()
	}
	handler.mux.HandleFunc("/", func(writer http.ResponseWriter, _ *http.Request) {
		writeError(writer, http.StatusNotFound, "not_found", "control API path not found")
	})
	return handler, nil
}

func (handler *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	setHeaders(writer.Header())
	handler.mux.ServeHTTP(writer, request)
}

func (handler *Handler) getOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			writer.Header().Set("Allow", http.MethodGet)
			writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
			return
		}
		next(writer, request)
	}
}

func setHeaders(header http.Header) {
	// no-transform keeps a CDN or proxy from compressing or rewriting the
	// response, which weakens or drops the ETag that optimistic writes need.
	header.Set("Cache-Control", "no-store, no-transform")
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

type errorEnvelope struct {
	Error     controlError `json:"error"`
	RequestID string       `json:"request_id"`
}

type controlError struct {
	Code      string        `json:"code"`
	Message   string        `json:"message"`
	Retryable bool          `json:"retryable"`
	Details   []errorDetail `json:"details"`
}

type errorDetail struct {
	Field             string   `json:"field,omitempty"`
	Reason            string   `json:"reason,omitempty"`
	Protocol          string   `json:"protocol,omitempty"`
	ServiceID         string   `json:"service_id,omitempty"`
	RequiredPlanTypes []string `json:"required_plan_types,omitempty"`
	RetryAfterSeconds int      `json:"retry_after_seconds,omitempty"`
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writeErrorDetails(writer, status, code, message, nil)
}

func writeValidationFailed(writer http.ResponseWriter, message string, details []errorDetail) {
	writeErrorDetails(writer, http.StatusBadRequest, "validation_failed", message, details)
}

func writeErrorDetails(writer http.ResponseWriter, status int, code, message string, details []errorDetail) {
	if details == nil {
		details = []errorDetail{}
	}
	writeJSON(writer, status, errorEnvelope{
		Error: controlError{
			Code: code, Message: message, Retryable: false, Details: details,
		},
		RequestID: newRequestID(),
	})
}

func newRequestID() string {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "req_unavailable"
	}
	return "req_" + hex.EncodeToString(value[:])
}
