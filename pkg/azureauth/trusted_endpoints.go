package azureauth

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/grafana/azure-prometheus-datasource/pkg/featureflags"
)

// These settings have the same names, defaults and behavior as in the Azure Data Explorer data
// source. Grafana passes the keys of the [plugin.grafana-azureprometheus-datasource] section in
// grafana.ini to this plugin only, as GF_PLUGIN_<KEY>, so the names do not clash with other plugins.
const (
	enforceTrustedEndpointsEnv   = "GF_PLUGIN_ENFORCE_TRUSTED_ENDPOINTS"
	allowUserTrustedEndpointsEnv = "GF_PLUGIN_ALLOW_USER_TRUSTED_ENDPOINTS"
	userTrustedEndpointsEnv      = "GF_PLUGIN_USER_TRUSTED_ENDPOINTS"
)

// getTrustedEndpoints returns the endpoints the data source may send Azure credentials to.
// A nil result means enforcement is disabled and any endpoint is allowed.
//
// Enforcement is on by default for all authentication methods. The
// grafana-azureprometheus-datasource.disable-trusted-endpoints OpenFeature flag disables it. An explicitly set
// enforce_trusted_endpoints overrides the default and the feature toggle. The endpoints in
// user_trusted_endpoints are added only when both enforce_trusted_endpoints and
// allow_user_trusted_endpoints are true.
func getTrustedEndpoints(ctx context.Context, prometheusResourceId string) ([]string, error) {
	override, err := enforceOverride()
	if err != nil {
		return nil, err
	}
	if !enforcementEnabled(ctx, override) {
		return nil, nil
	}
	return enforcedEndpoints(prometheusResourceId)
}

// enforceOverride returns the explicitly set enforce_trusted_endpoints, or nil when it isn't set.
func enforceOverride() (*bool, error) {
	if _, ok := os.LookupEnv(enforceTrustedEndpointsEnv); ok {
		enforce, err := envBoolOrDefault(enforceTrustedEndpointsEnv, true)
		if err != nil {
			return nil, err
		}
		return &enforce, nil
	}
	return nil, nil
}

// enforcementEnabled reports whether trusted endpoints are enforced for the request of ctx. The
// OpenFeature flag is evaluated on every call, so a change applies without rebuilding the data
// source instance.
func enforcementEnabled(ctx context.Context, override *bool) bool {
	if override != nil {
		return *override
	}
	return !featureflags.IsEnabled(ctx, featureflags.DisableTrustedEndpoints, false)
}

// enforcedEndpoints returns the endpoints to allow when enforcement is on.
func enforcedEndpoints(prometheusResourceId string) ([]string, error) {
	endpoint, err := trustedEndpointFromResourceId(prometheusResourceId)
	if err != nil {
		return nil, err
	}
	endpoints := []string{endpoint}

	allowUserEndpoints, err := envBoolOrDefault(allowUserTrustedEndpointsEnv, false)
	if err != nil {
		return nil, err
	}

	if allowUserEndpoints {
		for _, userEndpoint := range strings.Split(os.Getenv(userTrustedEndpointsEnv), ",") {
			if userEndpoint = strings.TrimSpace(userEndpoint); userEndpoint != "" {
				endpoints = append(endpoints, userEndpoint)
			}
		}
	}

	return endpoints, nil
}

// trustedEndpointFromResourceId turns the Prometheus resource ID of a cloud into the endpoint of
// its Azure Monitor workspaces. Workspace query endpoints are subdomains of the resource ID host,
// for example https://<workspace>.<region>.prometheus.monitor.azure.com.
func trustedEndpointFromResourceId(prometheusResourceId string) (string, error) {
	resourceId, err := url.Parse(prometheusResourceId)
	if err != nil || resourceId.Scheme == "" || resourceId.Hostname() == "" {
		return "", fmt.Errorf("endpoint resource ID (audience) '%s' invalid", prometheusResourceId)
	}

	return fmt.Sprintf("%s://*.%s", resourceId.Scheme, resourceId.Host), nil
}

func envBoolOrDefault(key string, defaultValue bool) (bool, error) {
	strValue := os.Getenv(key)
	if strValue == "" {
		return defaultValue, nil
	}

	value, err := strconv.ParseBool(strValue)
	if err != nil {
		return false, fmt.Errorf("environment variable '%s' has invalid bool value '%s': %w", key, strValue, err)
	}

	return value, nil
}
