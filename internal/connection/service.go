package connection

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/confluence"
	"github.com/BrightNetworks-kr/B-Flow/connectors/gmail"
	"github.com/BrightNetworks-kr/B-Flow/connectors/httprequest"
	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/BrightNetworks-kr/B-Flow/internal/oauth"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/usage"
	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	pool       *pgxpool.Pool
	cipher     *credential.Cipher
	jira       *jira.Client
	confluence *confluence.Client
	gmail      *gmail.Client
	http       *httprequest.Client
	tokens     *oauth.Manager
	// Google is BrightFlow's Google OAuth client, used for Gmail connections.
	// Gmail is unavailable without it.
	Google *GoogleApp
	// Atlassian is the server-owned OAuth app used for Jira Cloud.
	Atlassian *AtlassianApp
	// ReportConnection is the Jira Cloud connection that signs personal data
	// reports, normally one of the app owner's (ADR 0033). Empty: any.
	ReportConnection string
	// PublicURL is the origin the OAuth callback is served from.
	PublicURL string
	// RefuseInternalAuth rejects internal-use-only authentication methods (API
	// tokens). BrightFlow sets it unless BRIGHTFLOW_INTERNAL_AUTH=allow.
	RefuseInternalAuth bool
	// AllowDataCenter permits creating Jira Data Center connections (OAuth 2.0
	// incoming application links). BrightFlow is Atlassian Cloud only, so it is
	// off unless BRIGHTFLOW_JIRA_DATA_CENTER=allow. Existing Data Center
	// connections keep working, and can be edited, authorized and deleted.
	AllowDataCenter bool
	// Limits caps the number of connections per workspace (ADR 0017).
	Limits quota.Limits
}

// GoogleApp is an OAuth client registered with Google.
type GoogleApp struct{ ClientID, ClientSecret string }

func New(pool *pgxpool.Pool, cipher *credential.Cipher, client *jira.Client) *Service {
	return &Service{
		pool: pool, cipher: cipher, jira: client, tokens: oauth.New(pool, cipher),
		confluence: confluence.New(client.HTTP()), gmail: gmail.New(client.HTTP()),
		http: httprequest.New(client.HTTP()), PublicURL: "http://localhost:8080",
	}
}

// Confluence and Gmail return the connector clients used by workflow actions.
func (s *Service) Confluence() *confluence.Client { return s.confluence }
func (s *Service) Gmail() *gmail.Client           { return s.gmail }

// HTTPRequest returns the client of the http.request node. It shares the
// SSRF-restricted transport of the Atlassian connectors.
func (s *Service) HTTPRequest() *httprequest.Client { return s.http }

// Connectors lists the connector descriptors and whether each can be used here.
func (s *Service) Connectors() []Descriptor {
	jiraDescriptor := (jira.Connector{}).Descriptor()
	if !s.AllowDataCenter {
		// Hide the method so clients do not offer new Data Center connections.
		methods := make([]connector.AuthMethod, 0, len(jiraDescriptor.AuthMethods))
		for _, method := range jiraDescriptor.AuthMethods {
			if method.Type != jira.OAuthAuthorizationCode {
				methods = append(methods, method)
			}
		}
		jiraDescriptor.AuthMethods = methods
	}
	return []Descriptor{
		{Descriptor: jiraDescriptor, Available: true, JiraCloudAppAvailable: s.Atlassian != nil},
		{Descriptor: confluence.Descriptor(), Available: true},
		{Descriptor: gmail.Descriptor(), Available: s.Google != nil},
		{Descriptor: httprequest.Descriptor(), Available: true},
	}
}

// Descriptor is a connector descriptor and its availability on this instance.
type Descriptor struct {
	connector.Descriptor
	Available             bool `json:"available"`
	JiraCloudAppAvailable bool `json:"jiraCloudAppAvailable,omitempty"`
}

// Jira returns the connector client shared by the connection manager and the poller.
func (s *Service) Jira() *jira.Client { return s.jira }

type Connection struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Connector string `json:"connector"`
	jira.Config
	EventMode       string     `json:"eventMode"`
	Status          string     `json:"status"`
	Support         string     `json:"support"`
	AccountTimeZone string     `json:"accountTimeZone,omitempty"`
	LastTestedAt    *time.Time `json:"lastTestedAt,omitempty"`
	LastSuccessAt   *time.Time `json:"lastSuccessAt,omitempty"`
	LastError       string     `json:"lastError,omitempty"`
	// RateLimitedUntil is set while every request of the connection waits for
	// a quota; RateLimitReason names the limit when Jira said which one.
	RateLimitedUntil *time.Time `json:"rateLimitedUntil,omitempty"`
	RateLimitReason  string     `json:"rateLimitReason,omitempty"`
	// NearLimitAt is when Jira last reported that less than 20% of the quota
	// remained, within the last hour.
	NearLimitAt *time.Time `json:"nearLimitAt,omitempty"`
	Revision    int64      `json:"revision"`
	CreatedAt   time.Time  `json:"createdAt"`
}
type Input struct {
	Name string `json:"name"`
	// Connector is jira (the default), confluence or gmail.
	Connector string `json:"connector"`
	jira.Config
	EventMode string `json:"eventMode"`
	// Token is an API token (internal use only); ClientSecret belongs to OAuth client credentials.
	Token        string `json:"token"`
	ClientSecret string `json:"clientSecret"`
	Revision     int64  `json:"revision"`
}

// Option is the non-secret summary workflow editors use to pick a connection.
type Option struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Connector  string `json:"connector"`
	AuthType   string `json:"authType"`
	Status     string `json:"status"`
	DataCenter bool   `json:"dataCenter,omitempty"`
}

// Runtime is everything the engine needs to call a connection.
type Runtime struct {
	ID        string
	Connector string
	Workspace string
	Config    jira.Config
	Auth      connector.AuthProvider
	TimeZone  *time.Location
	Tenant    string
	// RateLimitedUntil is set while Jira asked to pause all requests for this connection.
	RateLimitedUntil time.Time
}
type Page struct {
	Items []Connection `json:"items"`
	Next  string       `json:"next,omitempty"`
}
type Ref struct{ ID, Workspace string }

var ErrConflict = errors.New("connection revision conflicts")
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_./+~=-]+$`)

func timePointer(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

func support(connectorType, authType string) string {
	descriptors := map[string]connector.Descriptor{
		"jira": (jira.Connector{}).Descriptor(), confluence.Type: confluence.Descriptor(), gmail.Type: gmail.Descriptor(),
		httprequest.Type: httprequest.Descriptor(),
	}
	for _, method := range descriptors[connectorType].AuthMethods {
		if method.Type == authType {
			return string(method.Support)
		}
	}
	return ""
}

func config(row dbsql.Connection) jira.Config {
	return jira.Config{AuthType: row.AuthType, Site: row.Site, CloudID: row.CloudID, Email: row.Email, ClientID: row.ClientID}
}

func entity(row dbsql.Connection) Connection {
	c := Connection{
		ID: row.ID, Name: row.Name, Connector: row.Connector, Config: config(row), EventMode: row.EventMode,
		Status: row.Status, Support: support(row.Connector, row.AuthType), AccountTimeZone: row.AccountTimeZone,
		LastTestedAt: timePointer(row.LastTestedAt), LastSuccessAt: timePointer(row.LastSuccessAt),
		LastError: row.LastError, Revision: row.Revision, CreatedAt: row.CreatedAt.Time,
	}
	now := time.Now()
	if row.RateLimitedUntil.Valid && row.RateLimitedUntil.Time.After(now) {
		c.RateLimitedUntil, c.RateLimitReason = &row.RateLimitedUntil.Time, row.RateLimitReason
	}
	if row.NearLimitAt.Valid && now.Sub(row.NearLimitAt.Time) < time.Hour {
		c.NearLimitAt = &row.NearLimitAt.Time
	}
	return c
}

func (s *Service) List(ctx context.Context, workspace, after string) (Page, error) {
	rows, err := dbsql.New(s.pool).ListConnections(ctx, dbsql.ListConnectionsParams{WorkspaceID: workspace, AfterID: after})
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: make([]Connection, 0, min(len(rows), 50))}
	for _, row := range rows[:min(len(rows), 50)] {
		page.Items = append(page.Items, entity(row))
	}
	if len(rows) > 50 {
		page.Next = rows[49].ID
	}
	return page, nil
}

func (s *Service) Get(ctx context.Context, ref Ref) (Connection, error) {
	row, err := dbsql.New(s.pool).GetConnection(ctx, dbsql.GetConnectionParams{WorkspaceID: ref.Workspace, ID: ref.ID})
	return entity(row), err
}

// grant is the stored credential of an authorization code connection.
type grant struct {
	ClientSecret string `json:"clientSecret,omitempty"`
	RefreshToken string `json:"refreshToken,omitempty"`
}

func (s *Service) Save(ctx context.Context, actor auth.Identity, id string, input Input) (Connection, error) {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 120 {
		return Connection{}, jira.ErrInput("invalid_connection_name")
	}
	if input.Connector == "" {
		input.Connector = "jira"
	}
	if input.EventMode == "" {
		input.EventMode = "polling"
	}
	if input.EventMode != "polling" {
		// Webhook and hybrid modes need the webhook gateway, which is not implemented yet.
		return Connection{}, jira.ErrInput("event_mode_unavailable")
	}
	secret, secretCode, err := s.checkInput(&input)
	if err != nil {
		return Connection{}, err
	}
	create := id == ""
	cloudGrant := input.Connector == "jira" && input.Config.CloudGrant()
	if create && s.refusesDataCenter(input) {
		return Connection{}, jira.ErrInput("data_center_not_available")
	}
	if input.Connector == httprequest.Type {
		if (create || secret != "") && !httprequest.ValidSecret(secret) {
			return Connection{}, jira.ErrInput(secretCode)
		}
	} else if (create || secret != "") && input.Connector != gmail.Type && !cloudGrant &&
		(len(secret) < 8 || len(secret) > 4096 || !tokenPattern.MatchString(secret)) {
		return Connection{}, jira.ErrInput(secretCode)
	}
	if create {
		id = credential.NewID()
	} else if input.Revision <= 0 {
		return Connection{}, jira.ErrInput("invalid_revision")
	}
	ref := Ref{ID: id, Workspace: actor.WorkspaceID}
	authorizationCode := input.AuthType == jira.OAuthAuthorizationCode
	var row dbsql.Connection
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		var err error
		action := "connection.created"
		if create {
			if err = s.Limits.CheckNewConnection(ctx, q, ref.Workspace); err != nil {
				return err
			}
			row, err = q.CreateConnection(ctx, dbsql.CreateConnectionParams{ID: id, WorkspaceID: ref.Workspace, Name: input.Name, AuthType: input.AuthType, Site: input.Site, CloudID: input.CloudID, Email: input.Email, ClientID: input.ClientID, EventMode: input.EventMode, Connector: input.Connector})
		} else {
			action = "connection.updated"
			old, getErr := q.GetConnection(ctx, dbsql.GetConnectionParams{ID: id, WorkspaceID: ref.Workspace})
			if getErr != nil {
				return getErr
			}
			if input.Revision != old.Revision {
				return ErrConflict
			}
			if old.Connector != input.Connector {
				return jira.ErrInput("connector_cannot_change")
			}
			if s.refusesDataCenter(input) && !config(old).DataCenter() {
				// Turning a Cloud connection into a Data Center one is a new Data Center connection.
				return jira.ErrInput("data_center_not_available")
			}
			if cloudGrant && config(old).CloudGrant() && old.Site == input.Site {
				input.CloudID = old.CloudID
			}
			if input.Connector == gmail.Type {
				// The account address is set by authorization, not by the form.
				input.Email = old.Email
			}
			changed := config(old) != input.Config
			if changed && secret == "" {
				return jira.ErrInput("new_token_required")
			}
			row, err = q.UpdateConnection(ctx, dbsql.UpdateConnectionParams{ID: id, WorkspaceID: ref.Workspace, Name: input.Name, AuthType: input.AuthType, Site: input.Site, CloudID: input.CloudID, Email: input.Email, ClientID: input.ClientID, EventMode: input.EventMode, Revision: input.Revision, CredentialsChanged: changed || secret != ""})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
			if err = q.ClearConnectionMetadata(ctx, id); err != nil {
				return err
			}
			if err = q.ClearOAuthToken(ctx, id); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		stored := secret
		if authorizationCode && (create || secret != "") {
			// A new client secret invalidates the refresh token: the connection must be authorized again.
			data, _ := json.Marshal(grant{ClientSecret: secret})
			stored = string(data)
		}
		if stored != "" {
			params := dbsql.PutCredentialParams{ConnectionID: id, KeyVersion: credential.Version, Ciphertext: s.cipher.Seal(ref.Workspace, id, stored)}
			if err = q.PutCredential(ctx, params); err != nil {
				return err
			}
		}
		return audit(ctx, q, actor, id, action)
	})
	return entity(row), err
}

// refusesDataCenter reports whether the input is a Jira Data Center connection
// that this instance does not accept new instances of.
func (s *Service) refusesDataCenter(input Input) bool {
	return !s.AllowDataCenter && input.Connector == "jira" && input.Config.DataCenter()
}

// checkInput validates a connection form per connector and returns the secret to store.
func (s *Service) checkInput(input *Input) (secret, code string, err error) {
	switch input.Connector {
	case "jira":
		if input.Config.CloudGrant() {
			if s.Atlassian == nil {
				return "", "", jira.ErrInput("jira_cloud_not_configured")
			}
			if input.Token != "" || input.ClientSecret != "" || input.Email != "" {
				return "", "", jira.ErrInput("invalid_connection_auth")
			}
			var err error
			input.Site, err = jira.CloudSite(input.Site)
			// The Cloud ID is only accepted from Atlassian's accessible resources.
			input.CloudID = ""
			return "", "", err
		}
		if _, err := input.Config.BaseURL(); err != nil {
			return "", "", err
		}
		if s.RefuseInternalAuth && support("jira", input.AuthType) == string(connector.InternalUseOnly) {
			// The service must not collect customers' API tokens (docs/compliance/atlassian.md).
			return "", "", jira.ErrInput("auth_method_not_available")
		}
		if input.Config.OAuth() {
			if input.Token != "" {
				return "", "", jira.ErrInput("invalid_jira_token")
			}
			return input.ClientSecret, "invalid_oauth_client_secret", nil
		}
		if input.ClientSecret != "" {
			return "", "", jira.ErrInput("invalid_oauth_client_secret")
		}
		return input.Token, "invalid_jira_token", nil
	case confluence.Type:
		if input.AuthType != jira.OAuthClientCredentials || input.Token != "" || input.Site != "" || input.Email != "" {
			return "", "", jira.ErrInput("invalid_connection_auth")
		}
		if !confluence.ValidCloudID(input.CloudID) {
			return "", "", jira.ErrInput("invalid_confluence_cloud_id")
		}
		// Same client ID rules as Jira service accounts.
		probe := jira.Config{AuthType: jira.OAuthClientCredentials, CloudID: input.CloudID, ClientID: input.ClientID}
		if _, err := probe.BaseURL(); err != nil {
			return "", "", err
		}
		return input.ClientSecret, "invalid_oauth_client_secret", nil
	case gmail.Type:
		if s.Google == nil {
			return "", "", jira.ErrInput("gmail_not_configured")
		}
		if input.AuthType != jira.OAuthAuthorizationCode || input.Token != "" || input.ClientSecret != "" ||
			input.Site != "" || input.CloudID != "" || input.ClientID != "" {
			return "", "", jira.ErrInput("invalid_connection_auth")
		}
		input.Email = ""
		return "", "", nil
	case httprequest.Type:
		return checkHTTP(input)
	}
	return "", "", jira.ErrInput("invalid_connector")
}

func (s *Service) Delete(ctx context.Context, actor auth.Identity, id string, revision int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := dbsql.New(tx)
		affected, err := q.DeleteConnection(ctx, dbsql.DeleteConnectionParams{WorkspaceID: actor.WorkspaceID, ID: id, Revision: revision})
		if err != nil {
			return err
		}
		if affected == 0 {
			_, err := q.GetConnection(ctx, dbsql.GetConnectionParams{WorkspaceID: actor.WorkspaceID, ID: id})
			if err != nil {
				return err
			}
			return ErrConflict
		}
		return audit(ctx, q, actor, id, "connection.deleted")
	})
}

func audit(ctx context.Context, q *dbsql.Queries, actor auth.Identity, id, action string) error {
	var uuid pgtype.UUID
	if err := uuid.Scan(id); err != nil {
		return err
	}
	return q.AuditResource(ctx, dbsql.AuditResourceParams{WorkspaceID: actor.WorkspaceID, ActorID: auth.UUID(actor.UserID), Action: action, ResourceID: uuid})
}

// Resolve loads a connection by ID for background work. The workspace is taken from the row.
func (s *Service) Resolve(ctx context.Context, id string) (Runtime, error) {
	row, err := dbsql.New(s.pool).GetConnectionByID(ctx, id)
	if err != nil {
		return Runtime{}, err
	}
	return s.runtime(row)
}

func (s *Service) runtime(row dbsql.GetConnectionByIDRow) (Runtime, error) {
	secret, err := s.cipher.Open(row.WorkspaceID, row.ID, row.KeyVersion, row.Ciphertext)
	if err != nil {
		return Runtime{}, err
	}
	cfg := jira.Config{AuthType: row.AuthType, Site: row.Site, CloudID: row.CloudID, Email: row.Email, ClientID: row.ClientID}
	runtime := Runtime{ID: row.ID, Connector: row.Connector, Workspace: row.WorkspaceID, Config: cfg, TimeZone: time.UTC, Tenant: strings.ToLower(row.CloudID), RateLimitedUntil: row.RateLimitedUntil.Time}
	if runtime.Tenant == "" {
		runtime.Tenant = strings.TrimPrefix(row.Site, "https://")
	}
	if zone, err := time.LoadLocation(row.AccountTimeZone); err == nil && row.AccountTimeZone != "" {
		runtime.TimeZone = zone
	}
	if row.Connector == httprequest.Type {
		runtime.Auth = httprequest.Auth{Scheme: row.AuthType, Username: row.Email, Header: row.ClientID, Secret: secret}
		return runtime, nil
	}
	switch cfg.AuthType {
	case jira.OAuthClientCredentials:
		runtime.Auth = s.tokens.Provider(oauth.Credentials{Workspace: row.WorkspaceID, ConnectionID: row.ID,
			Request: func(ctx context.Context, _ *dbsql.Queries) (oauth.Token, error) {
				issued, err := s.jira.RequestToken(ctx, row.ClientID, secret)
				return oauth.Token{AccessToken: issued.AccessToken, Scope: issued.Scope, ExpiresAt: issued.ExpiresAt}, err
			}})
	case jira.OAuthAuthorizationCode:
		runtime.Auth = s.tokens.Provider(oauth.Credentials{Workspace: row.WorkspaceID, ConnectionID: row.ID,
			Request: func(ctx context.Context, q *dbsql.Queries) (oauth.Token, error) {
				return s.refresh(ctx, q, row.WorkspaceID, row.ID, row.Connector, cfg)
			}})
	default:
		runtime.Auth = jira.StaticAuth{Config: cfg, Token: secret}
	}
	return runtime, nil
}

func (s *Service) resolve(ctx context.Context, ref Ref) (Runtime, error) {
	row, err := dbsql.New(s.pool).GetConnectionByID(ctx, ref.ID)
	if err == nil && row.WorkspaceID != ref.Workspace {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return Runtime{}, err
	}
	return s.runtime(row)
}

// Observe records an API request and updates the connection's health.
func (s *Service) Observe(ctx context.Context, connectionID, kind string, started time.Time, err error) {
	q := dbsql.New(s.pool)
	usage.Record(ctx, q, connectionID, kind, started, err)
	if connector.FeedbackFrom(ctx).NearLimit() {
		if markErr := q.MarkNearLimit(context.WithoutCancel(ctx), connectionID); markErr != nil {
			slog.Warn("Could not record the rate-limit warning")
		}
	}
	status := usage.Status(err)
	if err == nil {
		status = "CONNECTED"
	}
	if status == "" {
		return
	}
	params := dbsql.RecordConnectionOutcomeParams{ID: connectionID, Status: status}
	var classified connector.ClassifiedError
	if errors.As(err, &classified) {
		params.LastError = strings.ToLower(string(classified.Class()))
		var limit connector.RateLimitError
		scoped := errors.As(err, &limit)
		if classified.Class() == connector.ErrRateLimited && (!scoped || limit.PausesConnection()) {
			// A quota (or an unexplained limit): pause every request for this
			// connection until the requested time has passed. Burst and
			// per-item limits only delay the request that hit them (ADR 0027).
			wait := max(classified.RetryAfter(), time.Second)
			if classified.RetryAfter() == 0 {
				wait = time.Minute
			}
			params.RateLimitedUntil = pgtype.Timestamptz{Time: time.Now().Add(wait), Valid: true}
			if scoped {
				params.RateLimitReason = limit.RateLimitReason()
			}
		}
	}
	if recordErr := q.RecordConnectionOutcome(context.WithoutCancel(ctx), params); recordErr != nil {
		slog.Warn("Could not record connection status")
	}
}

func (s *Service) Options(ctx context.Context, workspace string) ([]Option, error) {
	rows, err := dbsql.New(s.pool).ListConnectionOptions(ctx, workspace)
	options := make([]Option, 0, len(rows))
	for _, row := range rows {
		options = append(options, Option{ID: row.ID, Name: row.Name, Connector: row.Connector, AuthType: row.AuthType, Status: row.Status, DataCenter: row.DataCenter.Bool})
	}
	return options, err
}

func (s *Service) Test(ctx context.Context, ref Ref) (json.RawMessage, error) {
	rt, err := s.resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	data, err := s.test(ctx, rt)
	usage.Record(ctx, dbsql.New(s.pool), ref.ID, usage.Test, started, err)
	params := dbsql.RecordConnectionTestParams{ID: ref.ID, Status: "CONNECTED"}
	if err != nil {
		params.Status = usage.Status(err)
		if params.Status == "" {
			params.Status = "UNREACHABLE"
		}
		params.LastError = "connection_test_failed"
	} else {
		var identity connector.Identity
		_ = json.Unmarshal(data, &identity)
		params.AccountTimeZone = identity.TimeZone
	}
	if recordErr := dbsql.New(s.pool).RecordConnectionTest(context.WithoutCancel(ctx), params); recordErr != nil {
		return nil, recordErr
	}
	return redact(data, ""), err
}

// test checks a connection against its service and returns the account it acts as.
func (s *Service) test(ctx context.Context, rt Runtime) (json.RawMessage, error) {
	switch rt.Connector {
	case confluence.Type:
		identity, err := s.confluence.Test(ctx, rt.Config.CloudID, rt.Auth)
		if err != nil {
			return nil, err
		}
		return json.Marshal(identity)
	case gmail.Type:
		// gmail.send cannot read the profile; obtaining an access token proves
		// the authorization is still valid.
		probe, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://gmail.googleapis.com/", nil)
		if err := rt.Auth.Authorize(ctx, probe); err != nil {
			return nil, err
		}
		return json.Marshal(connector.Identity{AccountID: rt.Config.Email, DisplayName: rt.Config.Email})
	case httprequest.Type:
		identity, err := s.http.Test(ctx, rt.Auth, rt.Config.Site)
		if err != nil {
			return nil, err
		}
		return json.Marshal(identity)
	}
	return s.jira.Test(ctx, rt.Config, rt.Auth)
}

func (s *Service) Execute(ctx context.Context, actor auth.Identity, id string, operation jira.Operation) (json.RawMessage, error) {
	rt, err := s.resolve(ctx, Ref{ID: id, Workspace: actor.WorkspaceID})
	if err != nil {
		return nil, err
	}
	if rt.Connector != "jira" {
		return nil, jira.ErrInput("unsupported_connector")
	}
	if operation.Mutates() {
		if err := audit(ctx, dbsql.New(s.pool), actor, id, "jira."+operation.Action+".requested"); err != nil {
			return nil, err
		}
	}
	started := time.Now()
	data, err := s.jira.Execute(ctx, rt.Config, rt.Auth, operation)
	s.Observe(ctx, id, usage.Action, started, err)
	return redact(data, secretOf(rt)), err
}

func secretOf(rt Runtime) string {
	if static, ok := rt.Auth.(jira.StaticAuth); ok {
		return static.Token
	}
	return ""
}

func (s *Service) Metadata(ctx context.Context, ref Ref, resource, key string, start int, refresh bool) (json.RawMessage, error) {
	rt, err := s.resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	if rt.Connector != "jira" {
		return nil, jira.ErrInput("unsupported_connector")
	}
	row, err := dbsql.New(s.pool).GetConnection(ctx, dbsql.GetConnectionParams{WorkspaceID: ref.Workspace, ID: ref.ID})
	if err != nil {
		return nil, err
	}
	q := dbsql.New(s.pool)
	cacheable := key == "" && start == 0
	if cacheable && !refresh {
		data, err := q.GetConnectionMetadata(ctx, dbsql.GetConnectionMetadataParams{ID: ref.ID, WorkspaceID: ref.Workspace, Revision: row.Revision, Resource: resource})
		if err == nil {
			return data, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	started := time.Now()
	data, err := s.jira.Metadata(ctx, rt.Config, rt.Auth, resource, key, start)
	s.Observe(ctx, ref.ID, usage.Metadata, started, err)
	if err != nil {
		return nil, err
	}
	data = redact(data, secretOf(rt))
	if cacheable {
		err = q.PutConnectionMetadata(ctx, dbsql.PutConnectionMetadataParams{ID: ref.ID, WorkspaceID: ref.Workspace, Revision: row.Revision, Resource: resource, Value: data})
	}
	return data, err
}

func redact(data json.RawMessage, token string) json.RawMessage {
	// Jira errors are discarded at the HTTP boundary. Also redact tokens that
	// appear in a successful response before returning or caching it.
	if len(data) == 0 || token == "" || !strings.Contains(string(data), token) {
		return data
	}
	masked := json.RawMessage(strings.ReplaceAll(string(data), token, "[REDACTED]"))
	if !json.Valid(masked) {
		return json.RawMessage("null")
	}
	return masked
}

// checkHTTP validates an http connection: the base URL is stored as the site,
// a Basic user name as the email and a custom header name as the client ID.
// The token, password or header value is the encrypted secret.
func checkHTTP(input *Input) (secret, code string, err error) {
	if input.CloudID != "" || input.ClientSecret != "" {
		return "", "", jira.ErrInput("invalid_connection_auth")
	}
	site, err := httprequest.ValidBaseURL(input.Site)
	if err != nil {
		return "", "", jira.ErrInput(err.Error())
	}
	input.Site = site
	input.Email, input.ClientID = strings.TrimSpace(input.Email), strings.TrimSpace(input.ClientID)
	switch input.AuthType {
	case httprequest.AuthBearer:
		if input.Email != "" || input.ClientID != "" {
			return "", "", jira.ErrInput("invalid_connection_auth")
		}
	case httprequest.AuthBasic:
		if !httprequest.ValidUsername(input.Email) || input.ClientID != "" {
			return "", "", jira.ErrInput("http_invalid_username")
		}
	case httprequest.AuthHeader:
		if !httprequest.ValidHeaderName(input.ClientID) || input.Email != "" {
			return "", "", jira.ErrInput("http_invalid_header_name")
		}
	default:
		return "", "", jira.ErrInput("invalid_connection_auth")
	}
	return input.Token, "http_invalid_secret", nil
}
