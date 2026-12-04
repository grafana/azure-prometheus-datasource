package azureauth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"

	"github.com/grafana/grafana-azure-sdk-go/v2/azcredentials"
	"github.com/grafana/grafana-azure-sdk-go/v2/azhttpclient"
	"github.com/grafana/grafana-azure-sdk-go/v2/azsettings"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	sdkhttpclient "github.com/grafana/grafana-plugin-sdk-go/backend/httpclient"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"

	"github.com/grafana/grafana-prometheus-datasource/pkg/promlib/utils"
)

func ConfigureAzureAuthentication(ctx context.Context, settings backend.DataSourceInstanceSettings, azureSettings *azsettings.AzureSettings, clientOpts *sdkhttpclient.Options, log log.Logger) error {
	jsonData, err := utils.GetJsonData(settings)
	if err != nil {
		return fmt.Errorf("failed to get jsonData: %w", err)
	}
	credentials, err := azcredentials.FromDatasourceData(jsonData, settings.DecryptedSecureJSONData)
	if err != nil {
		err = fmt.Errorf("invalid Azure credentials: %w", err)
		return err
	}

	if credentials != nil {
		resourceId, err := getPrometheusResourceId(azureSettings, credentials)
		if err != nil {
			return err
		}

		scopes, err := audienceToScopes(resourceId)
		if err != nil {
			return err
		}

		override, err := enforceOverride()
		if err != nil {
			return fmt.Errorf("invalid trusted endpoints configuration: %w", err)
		}

		open, err := newAzureMiddleware(azureSettings, credentials, scopes, nil)
		if err != nil {
			return err
		}

		// An explicit enforce_trusted_endpoints=false disables enforcement regardless of the feature flag, so the
		// endpoint settings aren't parsed.
		if override != nil && !*override {
			clientOpts.Middlewares = append(clientOpts.Middlewares, open)
			return nil
		}

		endpoints, err := enforcedEndpoints(resourceId)
		if err != nil {
			return fmt.Errorf("invalid trusted endpoints configuration: %w", err)
		}

		// Build one middleware that enforces the allowlist and one that doesn't. The effective middleware is selected
		// per request.
		enforced, err := newAzureMiddleware(azureSettings, credentials, scopes, endpoints)
		if err != nil {
			return fmt.Errorf("invalid trusted endpoints configuration: %w", err)
		}
		clientOpts.Middlewares = append(clientOpts.Middlewares, perRequestEnforcement(enforced, open, override))
	}

	return nil
}

func newAzureMiddleware(azureSettings *azsettings.AzureSettings, credentials azcredentials.AzureCredentials, scopes, endpoints []string) (sdkhttpclient.Middleware, error) {
	authOpts := azhttpclient.NewAuthOptions(azureSettings)
	authOpts.AllowUserIdentity()
	authOpts.Scopes(scopes)
	if endpoints != nil {
		if err := authOpts.AllowedEndpoints(endpoints); err != nil {
			return nil, err
		}
	}
	return azhttpclient.AzureMiddleware(authOpts, credentials), nil
}

// perRequestEnforcement sends each request through the middleware that enforces trusted endpoints
// or the one that doesn't, depending on enforcementEnabled for the request context.
func perRequestEnforcement(enforced, open sdkhttpclient.Middleware, override *bool) sdkhttpclient.Middleware {
	return sdkhttpclient.NamedMiddlewareFunc("AzureAuthentication", func(opts sdkhttpclient.Options, next http.RoundTripper) http.RoundTripper {
		enforcedRT := enforced.CreateMiddleware(opts, next)
		openRT := open.CreateMiddleware(opts, next)
		return sdkhttpclient.RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if enforcementEnabled(req.Context(), override) {
				return enforcedRT.RoundTrip(req)
			}
			return openRT.RoundTrip(req)
		})
	})
}

func getPrometheusResourceId(settings *azsettings.AzureSettings, credentials azcredentials.AzureCredentials) (string, error) {
	// Extract cloud from credentials
	azureCloud, err := azcredentials.GetAzureCloud(settings, credentials)
	if err != nil {
		return "", err
	}

	cloudSettings, err := settings.GetCloud(azureCloud)
	if err != nil {
		return "", err
	}

	// Get the Prometheus resource ID for the given cloud
	resourceId, ok := cloudSettings.Properties["prometheusResourceId"]
	if !ok {
		return "", fmt.Errorf("the Azure cloud '%s' doesn't have configuration for Prometheus", azureCloud)
	}
	return resourceId, nil
}

func audienceToScopes(audience string) ([]string, error) {
	resourceId, err := url.Parse(audience)
	if err != nil || resourceId.Scheme == "" || resourceId.Host == "" {
		err = fmt.Errorf("endpoint resource ID (audience) '%s' invalid", audience)
		return nil, err
	}

	resourceId.Path = path.Join(resourceId.Path, ".default")
	scopes := []string{resourceId.String()}
	return scopes, nil
}
