package stack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const cloudflareIPs = "https://api.cloudflare.com/client/v4/ips"
const trustOutputLimit = 128 << 10

type ProxyTrust struct {
	Addresses []string `json:"addresses" yaml:"addresses"`
	Headers   []string `json:"headers" yaml:"headers"`
}

type TrustPolicy struct {
	Source string `json:"source"`
	ProxyTrust
	Task []string `json:"task,omitempty"`
}

func trustPath(environment string) string {
	return "trusted-proxies." + environment + ".json"
}

func LoadTrustPolicy(dir, environment string) (*TrustPolicy, error) {
	var policy TrustPolicy
	if err := readConfig(dir, trustPath(environment), &policy); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if err := policy.Normalize(); err != nil {
		return nil, fmt.Errorf("%s: %w", trustPath(environment), err)
	}
	return &policy, nil
}

var trustHeader = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

func (p *TrustPolicy) Normalize() error {
	switch p.Source {
	case "cloudflare":
		if len(p.Task) > 0 || len(p.Headers) > 0 {
			return errors.New("Cloudflare uses Ship's built-in fetcher and CF-Connecting-IP header")
		}
	case "manual":
		headers, err := NormalizeTrustHeaders(p.Headers)
		if err != nil {
			return err
		}
		p.Headers = headers
		if len(p.Task) > 0 && strings.TrimSpace(p.Task[0]) == "" {
			return errors.New("trusted proxy task needs an executable")
		}
	default:
		return errors.New("choose trusted proxy source cloudflare or manual")
	}
	if len(p.Addresses) == 0 {
		if p.Source == "manual" && len(p.Task) == 0 {
			return errors.New("add at least one trusted IP or CIDR, or configure a task")
		}
		return nil
	}
	normalized, err := normalizeTrustAddresses(p.Addresses)
	if err != nil {
		return err
	}
	p.Addresses = normalized
	return nil
}

func NormalizeTrustHeaders(input []string) ([]string, error) {
	if len(input) == 0 || len(input) > 8 {
		return nil, errors.New("supply one to eight client-IP header names")
	}
	headers := make([]string, 0, len(input))
	for _, header := range input {
		if !trustHeader.MatchString(header) {
			return nil, fmt.Errorf("invalid client-IP header %q", header)
		}
		header = http.CanonicalHeaderKey(header)
		switch header {
		case "Forwarded", "Host", "Authorization", "Cookie", "Connection", "Upgrade", "Content-Length", "Content-Type", "Transfer-Encoding",
			"X-Forwarded-Proto", "X-Forwarded-Host", "X-Forwarded-Port", "X-Forwarded-Prefix":
			return nil, fmt.Errorf("%s is not an eligible client-IP header", header)
		}
		if !slices.Contains(headers, header) {
			headers = append(headers, header)
		}
	}
	return headers, nil
}

func normalizeTrustAddresses(addresses []string) ([]string, error) {
	if len(addresses) == 0 || len(addresses) > 1024 {
		return nil, errors.New("a trusted proxy list must contain 1 to 1024 IP addresses or CIDRs")
	}
	unique := map[string]bool{}
	for _, value := range addresses {
		value = strings.TrimSpace(value)
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			ip, addrErr := netip.ParseAddr(value)
			if addrErr != nil || ip.Zone() != "" {
				return nil, fmt.Errorf("invalid trusted IP or CIDR %q", value)
			}
			ip = ip.Unmap()
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		}
		ip, bits := prefix.Addr(), prefix.Bits()
		if ip.Is4In6() {
			if bits <= 96 {
				return nil, fmt.Errorf("use an IPv4 CIDR for %q", value)
			}
			prefix = netip.PrefixFrom(ip.Unmap(), bits-96)
		}
		if prefix.Bits() == 0 {
			return nil, fmt.Errorf("refusing to trust the entire Internet (%s)", value)
		}
		unique[prefix.Masked().String()] = true
	}
	values := make([]string, 0, len(unique))
	for value := range unique {
		values = append(values, value)
	}
	slices.Sort(values)
	return values, nil
}

func (p *TrustPolicy) effective() (*ProxyTrust, error) {
	if p == nil {
		return nil, nil
	}
	if len(p.Addresses) == 0 {
		return nil, errors.New("trusted proxy list has not been fetched; run ./ship trust refresh")
	}
	headers := p.Headers
	if p.Source == "cloudflare" {
		headers = []string{"CF-Connecting-IP"}
	}
	return &ProxyTrust{Addresses: p.Addresses, Headers: headers}, nil
}

func (p TrustPolicy) resolve(ctx context.Context, dir string) (TrustPolicy, error) {
	if err := p.Normalize(); err != nil {
		return p, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var addresses []string
	var err error
	switch {
	case p.Source == "cloudflare":
		addresses, err = fetchCloudflare(ctx)
	case len(p.Task) > 0:
		addresses, err = proxyTask(ctx, dir, p.Task)
	default:
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Addresses, err = normalizeTrustAddresses(addresses)
	return p, err
}

func fetchCloudflare(ctx context.Context) ([]string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, cloudflareIPs, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch Cloudflare IP ranges: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Cloudflare IP API returned HTTP %d", response.StatusCode)
	}
	return decodeCloudflareRanges(io.LimitReader(response.Body, trustOutputLimit+1))
}

func decodeCloudflareRanges(body io.Reader) ([]string, error) {
	var payload struct {
		Success bool
		Result  struct {
			IPv4 []string `json:"ipv4_cidrs"`
			IPv6 []string `json:"ipv6_cidrs"`
		}
	}
	if err := decodeTrustJSON(body, &payload); err != nil {
		return nil, fmt.Errorf("Cloudflare IP API: %w", err)
	}
	if !payload.Success || len(payload.Result.IPv4) == 0 || len(payload.Result.IPv6) == 0 {
		return nil, errors.New("Cloudflare IP API did not return both address families")
	}
	return append(payload.Result.IPv4, payload.Result.IPv6...), nil
}

type trustTaskOutput struct {
	data bytes.Buffer
}

func (o *trustTaskOutput) Write(data []byte) (int, error) {
	if len(data) > trustOutputLimit-o.data.Len() {
		return 0, errors.New("trusted proxy task output exceeds 128 KiB")
	}
	return o.data.Write(data)
}

func proxyTask(ctx context.Context, dir string, argv []string) ([]string, error) {
	executable := argv[0]
	if !filepath.IsAbs(executable) && strings.ContainsAny(executable, "/\\") {
		executable = filepath.Join(dir, executable)
	}
	command := exec.CommandContext(ctx, executable, argv[1:]...)
	command.Dir = dir
	command.WaitDelay = time.Second
	output := &trustTaskOutput{}
	command.Stdout = output
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fmt.Errorf("trusted proxy task failed: %w", err)
	}
	var result []string
	if err := decodeTrustJSON(&output.data, &result); err != nil {
		return nil, fmt.Errorf("trusted proxy task must print a JSON array of IP or CIDR strings: %w", err)
	}
	return result, nil
}

func decodeTrustJSON(in io.Reader, target any) error {
	data, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	if len(data) > trustOutputLimit {
		return errors.New("trusted proxy source returned more than 128 KiB")
	}
	if err := json.Unmarshal(data, target); err != nil {
		return err
	}
	return nil
}
