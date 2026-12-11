package probe

// Curl measures the time to fetch a URL completely. The probe fetches the
// URL with Go's HTTP client, without running the curl program.

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// maximumBodyBytes is the largest number of body bytes that the probe reads.
const maximumBodyBytes = 16 << 20

// curlProbeType returns the probe type that times the fetching of a URL.
func curlProbeType() probeType {
	pinger := perTargetPinger[curlTargetSettings]{
		description: TypeDescription{
			Type:    "Curl",
			Summary: "Measures the time to fetch a complete response, including name resolution, connection, TLS and body transfer, like curl's time_total.",
			Settings: append(perTargetSettings("10"),
				SettingDescription{Name: "urlformat", SettableOnTarget: true, DefaultValue: "http://%host%/", Meaning: "URL to fetch (%host% is replaced by the target's host)"},
				SettingDescription{Name: "expect", SettableOnTarget: true, DefaultValue: "", Meaning: "text that the response body must contain for the ping to succeed"},
				SettingDescription{Name: "follow_redirects", SettableOnTarget: true, DefaultValue: "no", Meaning: "follow HTTP redirects (the time includes all requests)"},
				SettingDescription{Name: "insecure_ssl", SettableOnTarget: true, DefaultValue: "no", Meaning: "accept invalid TLS certificates"},
				SettingDescription{Name: "agent", SettableOnTarget: true, DefaultValue: "retrospectrum", Meaning: "User-Agent header"},
			),
		},
		method:              "HTTP GET with a new connection per ping",
		parseTargetSettings: parseCurlTargetSettings,
		ping:                fetchURL,
	}
	return pinger.probeType()
}

// curlTargetSettings contains the checked settings of one target.
type curlTargetSettings struct {
	timeout         time.Duration
	urlFormat       string
	expectedText    string
	followRedirects bool
	insecureSSL     bool
	userAgent       string
}

// parseCurlTargetSettings reads the settings of one target.
func parseCurlTargetSettings(settings Settings) (curlTargetSettings, error) {
	timeout, err := settings.seconds("timeout", 10, 0.001, 600)
	if err != nil {
		return curlTargetSettings{}, err
	}
	urlFormat := settings.text("urlformat", "http://%host%/")
	isHTTPURL := strings.HasPrefix(urlFormat, "http://") || strings.HasPrefix(urlFormat, "https://")
	if !isHTTPURL {
		return curlTargetSettings{}, newSettingError("urlformat", "setting urlformat = %q: must start with http:// or https://", urlFormat)
	}
	followRedirects, err := settings.boolean("follow_redirects", false)
	if err != nil {
		return curlTargetSettings{}, err
	}
	insecureSSL, err := settings.boolean("insecure_ssl", false)
	if err != nil {
		return curlTargetSettings{}, err
	}
	targetSettings := curlTargetSettings{
		timeout:         timeout,
		urlFormat:       urlFormat,
		expectedText:    settings.text("expect", ""),
		followRedirects: followRedirects,
		insecureSSL:     insecureSSL,
		userAgent:       settings.text("agent", "retrospectrum"),
	}
	return targetSettings, nil
}

// expandURLFormat puts the host into the URL format. IPv6 addresses are
// enclosed in brackets. For example, "2001:db8::1" becomes "[2001:db8::1]".
// Hosts written as "host:port" are used unchanged.
func expandURLFormat(format string, host string) string {
	hostInURL := host
	address := net.ParseIP(host)
	isIPv6Address := address != nil && address.To4() == nil
	if isIPv6Address {
		hostInURL = "[" + host + "]"
	}
	return strings.ReplaceAll(format, "%host%", hostInURL)
}

// fetchURL times the fetch of the host's URL, from the name lookup until
// the whole body has been read. The name lookup is part of the time.
// Therefore, fetchURL uses the cache of resolved addresses only for
// GatewayHost. Go's HTTP client cannot resolve GatewayHost.
func fetchURL(ctx context.Context, addresses *resolveCache, host string, settings curlTargetSettings) (time.Duration, string, error) {
	if host == GatewayHost {
		address, err := addresses.resolve(ctx, host)
		if err != nil {
			return 0, "", err
		}
		host = address.String()
	}
	targetURL := expandURLFormat(settings.urlFormat, host)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, targetURL, err
	}
	request.Header.Set("User-Agent", settings.userAgent)
	client := newCurlClient(settings)
	startedAt := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return 0, targetURL, err
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maximumBodyBytes))
	// The error from Close is ignored, because the body is not read any
	// further.
	_ = response.Body.Close()
	elapsed := time.Since(startedAt)
	if err != nil {
		return 0, targetURL, fmt.Errorf("reading the body of %s: %w", targetURL, err)
	}
	isExpected := settings.expectedText == "" || bytes.Contains(body, []byte(settings.expectedText))
	if !isExpected {
		return 0, targetURL, fmt.Errorf("response from %s (HTTP %d) does not contain %q",
			targetURL, response.StatusCode, settings.expectedText)
	}
	return elapsed, targetURL, nil
}

// newCurlClient returns an HTTP client that opens a new connection for each
// ping, as a separate run of curl does. The client never uses a proxy,
// because the probe measures the path to the target.
func newCurlClient(targetSettings curlTargetSettings) *http.Client {
	client := &http.Client{
		Timeout: targetSettings.timeout,
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: targetSettings.insecureSSL},
		},
	}
	if !targetSettings.followRedirects {
		client.CheckRedirect = useLastResponse
	}
	return client
}

// useLastResponse is the CheckRedirect function of clients that must not
// follow redirects. The client then returns the redirect as the response.
func useLastResponse(request *http.Request, previousRequests []*http.Request) error {
	return http.ErrUseLastResponse
}
