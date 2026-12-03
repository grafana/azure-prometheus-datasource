package azureauth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/grafana/azure-prometheus-datasource/pkg/featureflags"
	"github.com/grafana/grafana-azure-sdk-go/v2/azsettings"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	sdkhttpclient "github.com/grafana/grafana-plugin-sdk-go/backend/httpclient"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"
	"github.com/grafana/grafana-plugin-sdk-go/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTrustedEndpoints(t *testing.T) {
	const publicResourceId = "https://prometheus.monitor.azure.com"

	t.Run("should enforce trusted endpoints by default", func(t *testing.T) {
		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://*.prometheus.monitor.azure.com"}, endpoints)
	})

	t.Run("should enforce trusted endpoints when the setting is empty", func(t *testing.T) {
		t.Setenv(enforceTrustedEndpointsEnv, "")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://*.prometheus.monitor.azure.com"}, endpoints)
	})

	t.Run("should enforce trusted endpoints when the setting is true", func(t *testing.T) {
		t.Setenv(enforceTrustedEndpointsEnv, "true")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://*.prometheus.monitor.azure.com"}, endpoints)
	})

	t.Run("should not enforce trusted endpoints when the setting is false", func(t *testing.T) {
		t.Setenv(enforceTrustedEndpointsEnv, "false")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Nil(t, endpoints)
	})

	t.Run("should not enforce trusted endpoints when the feature flag is enabled", func(t *testing.T) {
		endpoints, err := getTrustedEndpoints(withDisableTrustedEndpointsFlag(t, true), publicResourceId)
		require.NoError(t, err)
		assert.Nil(t, endpoints)
	})

	t.Run("should enforce trusted endpoints when the feature flag is disabled", func(t *testing.T) {
		endpoints, err := getTrustedEndpoints(withDisableTrustedEndpointsFlag(t, false), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://*.prometheus.monitor.azure.com"}, endpoints)
	})

	t.Run("should let an explicit setting override the feature flag", func(t *testing.T) {
		tests := []struct {
			name     string
			value    string
			expected []string
		}{
			{name: "true", value: "true", expected: []string{"https://*.prometheus.monitor.azure.com"}},
			{name: "empty", value: "", expected: []string{"https://*.prometheus.monitor.azure.com"}},
			{name: "false", value: "false", expected: nil},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Setenv(enforceTrustedEndpointsEnv, tt.value)

				endpoints, err := getTrustedEndpoints(withDisableTrustedEndpointsFlag(t, true), publicResourceId)
				require.NoError(t, err)
				assert.Equal(t, tt.expected, endpoints)
			})
		}
	})

	t.Run("should use the Prometheus resource ID of the cloud", func(t *testing.T) {
		tests := map[string]string{
			"https://prometheus.monitor.azure.us":                 "https://*.prometheus.monitor.azure.us",
			"https://prometheus.monitor.azure.cn":                 "https://*.prometheus.monitor.azure.cn",
			"https://prometheus.monitor.azure.cloud1.contoso.com": "https://*.prometheus.monitor.azure.cloud1.contoso.com",
		}
		for resourceId, expected := range tests {
			endpoints, err := getTrustedEndpoints(context.Background(), resourceId)
			require.NoError(t, err)
			assert.Equal(t, []string{expected}, endpoints)
		}
	})

	t.Run("should add user trusted endpoints when allowed", func(t *testing.T) {
		t.Setenv(enforceTrustedEndpointsEnv, "true")
		t.Setenv(allowUserTrustedEndpointsEnv, "true")
		t.Setenv(userTrustedEndpointsEnv, "https://*.custom1.com, https://custom2.com:8443,")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{
			"https://*.prometheus.monitor.azure.com",
			"https://*.custom1.com",
			"https://custom2.com:8443",
		}, endpoints)
	})

	t.Run("should add user trusted endpoints when allowed and enforcement is on by default", func(t *testing.T) {
		t.Setenv(allowUserTrustedEndpointsEnv, "true")
		t.Setenv(userTrustedEndpointsEnv, "https://*.custom1.com")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://*.prometheus.monitor.azure.com", "https://*.custom1.com"}, endpoints)
	})

	t.Run("should ignore user trusted endpoints when not allowed", func(t *testing.T) {
		t.Setenv(userTrustedEndpointsEnv, "https://*.custom1.com")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Equal(t, []string{"https://*.prometheus.monitor.azure.com"}, endpoints)
	})

	t.Run("should ignore user trusted endpoints when enforcement is off", func(t *testing.T) {
		t.Setenv(enforceTrustedEndpointsEnv, "false")
		t.Setenv(allowUserTrustedEndpointsEnv, "true")
		t.Setenv(userTrustedEndpointsEnv, "https://*.custom1.com")

		endpoints, err := getTrustedEndpoints(context.Background(), publicResourceId)
		require.NoError(t, err)
		assert.Nil(t, endpoints)
	})

	t.Run("should return error for an invalid enforce setting", func(t *testing.T) {
		t.Setenv(enforceTrustedEndpointsEnv, "invalid")

		_, err := getTrustedEndpoints(context.Background(), publicResourceId)
		assert.ErrorContains(t, err, enforceTrustedEndpointsEnv)
	})

	t.Run("should return error for an invalid allow setting", func(t *testing.T) {
		t.Setenv(allowUserTrustedEndpointsEnv, "invalid")

		_, err := getTrustedEndpoints(context.Background(), publicResourceId)
		assert.ErrorContains(t, err, allowUserTrustedEndpointsEnv)
	})

	t.Run("should return error for an invalid resource ID", func(t *testing.T) {
		_, err := getTrustedEndpoints(context.Background(), "prometheus.monitor.azure.com")
		assert.Error(t, err)
	})
}

func TestConfigureAzureAuthenticationTrustedEndpoints(t *testing.T) {
	var tokenRequests atomic.Int32
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenRequests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer tokenServer.Close()

	var targetRequests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	// externalRequests counts requests that would have been sent to a host other than the local target server.
	var externalRequests atomic.Int32

	azureSettings := &azsettings.AzureSettings{
		AzureAuthEnabled:    true,
		UserIdentityEnabled: true,
		UserIdentityTokenEndpoint: &azsettings.TokenEndpointSettings{
			TokenUrl:     tokenServer.URL,
			ClientId:     "client-id",
			ClientSecret: "client-secret",
		},
	}
	settings := backend.DataSourceInstanceSettings{
		URL:      target.URL,
		JSONData: []byte(`{ "azureCredentials": { "authType": "currentuser" } }`),
	}

	sendTo := func(t *testing.T, ctx context.Context, url string) error {
		opts := &sdkhttpclient.Options{CustomOptions: map[string]any{}}
		err := ConfigureAzureAuthentication(context.Background(), settings, azureSettings, opts, log.NewNullLogger())
		require.NoError(t, err)

		// This middleware guards against forwarding a request to a host other than the local target server.
		opts.Middlewares = append(opts.Middlewares, sdkhttpclient.NamedMiddlewareFunc("test-network-guard",
			func(_ sdkhttpclient.Options, next http.RoundTripper) http.RoundTripper {
				return sdkhttpclient.RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host != strings.TrimPrefix(target.URL, "http://") {
						externalRequests.Add(1)
						return nil, fmt.Errorf("test blocked a request to external host %q", req.URL.Host)
					}
					return next.RoundTrip(req)
				})
			}))

		client, err := sdkhttpclient.New(*opts)
		require.NoError(t, err)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		require.NoError(t, err)

		resp, err := client.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		return err
	}

	send := func(t *testing.T, ctx context.Context) error {
		return sendTo(t, ctx, target.URL+"/api/v1/query")
	}

	reset := func() {
		externalRequests.Store(0)
		tokenRequests.Store(0)
		targetRequests.Store(0)
	}

	t.Run("should block a request to an endpoint that is not trusted", func(t *testing.T) {
		reset()

		err := send(t, context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is not allowed by the datasource")
		assert.Zero(t, tokenRequests.Load(), "no token should be requested")
		assert.Zero(t, targetRequests.Load(), "the endpoint should not be called")
	})

	t.Run("should pass the endpoint check for a user trusted endpoint", func(t *testing.T) {
		reset()
		t.Setenv(enforceTrustedEndpointsEnv, "true")
		t.Setenv(allowUserTrustedEndpointsEnv, "true")
		t.Setenv(userTrustedEndpointsEnv, target.URL)

		// The request has no signed-in user, so getting the token fails. It must fail after the
		// endpoint check, not because of it.
		err := send(t, context.Background())
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "is not allowed by the datasource")
		assert.Zero(t, targetRequests.Load(), "the endpoint should not be called without a token")
	})

	t.Run("should only allow workspace URLs", func(t *testing.T) {
		tests := []struct {
			name    string
			url     string
			allowed bool
		}{
			{name: "workspace URL", url: "https://ws-1.eastus.prometheus.monitor.azure.com/api/v1/query", allowed: true},
			{name: "non-workspace URL", url: "https://prometheus.monitor.azure.com.example.com", allowed: false},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				reset()
				t.Setenv(enforceTrustedEndpointsEnv, "true")

				// The request has no signed-in user, so an allowed URL fails at getting the token,
				// after the endpoint check and before any network call.
				err := sendTo(t, context.Background(), tt.url)
				require.Error(t, err)
				require.Zero(t, externalRequests.Load(), "the request must not leave the test")
				if tt.allowed {
					assert.NotContains(t, err.Error(), "is not allowed by the datasource")
				} else {
					assert.Contains(t, err.Error(), "is not allowed by the datasource")
				}
			})
		}
	})

	t.Run("should not check the endpoint when enforcement is off", func(t *testing.T) {
		reset()
		t.Setenv(enforceTrustedEndpointsEnv, "false")

		err := send(t, context.Background())
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "is not allowed by the datasource")
	})

	t.Run("should return error for an invalid user trusted endpoint", func(t *testing.T) {
		t.Setenv(allowUserTrustedEndpointsEnv, "true")
		t.Setenv(userTrustedEndpointsEnv, "custom.example.com")

		opts := &sdkhttpclient.Options{CustomOptions: map[string]any{}}
		err := ConfigureAzureAuthentication(context.Background(), settings, azureSettings, opts, log.NewNullLogger())
		assert.ErrorContains(t, err, "invalid trusted endpoints configuration")
	})

	t.Run("should not check the endpoint when the feature flag is enabled", func(t *testing.T) {
		reset()

		err := send(t, withDisableTrustedEndpointsFlag(t, true))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "is not allowed by the datasource")
	})

	t.Run("should pick up a feature flag change without rebuilding the client", func(t *testing.T) {
		reset()
		opts := &sdkhttpclient.Options{CustomOptions: map[string]any{}}
		require.NoError(t, ConfigureAzureAuthentication(context.Background(), settings, azureSettings, opts, log.NewNullLogger()))
		client, err := sdkhttpclient.New(*opts)
		require.NoError(t, err)

		do := func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL+"/api/v1/query", nil)
			require.NoError(t, err)
			resp, err := client.Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			return err
		}

		err = do(withDisableTrustedEndpointsFlag(t, false))
		require.ErrorContains(t, err, "is not allowed by the datasource")

		// The request has no signed-in user, so getting the token fails. It must fail after the
		// endpoint check, not because of it.
		err = do(withDisableTrustedEndpointsFlag(t, true))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "is not allowed by the datasource")
	})
}

// withDisableTrustedEndpointsFlag returns a request context whose host advertises an OFREP
// endpoint that evaluates the disable-trusted-endpoints flag to the given value.
func withDisableTrustedEndpointsFlag(t *testing.T, enabled bool) context.Context {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"key":     featureflags.DisableTrustedEndpoints,
			"value":   enabled,
			"reason":  "STATIC",
			"variant": "default",
		})
	}))
	t.Cleanup(srv.Close)

	cfg := config.NewGrafanaCfg(map[string]string{
		config.OpenFeatureProviderURL:  srv.URL,
		config.OpenFeatureProviderType: "ofrep",
	})
	ctx := config.WithGrafanaConfig(context.Background(), cfg)
	return backend.WithPluginContext(ctx, backend.PluginContext{Namespace: "stacks-1"})
}
