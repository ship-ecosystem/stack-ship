package stack

import (
	"fmt"
	"slices"
	"strings"
)

func writeCaddyRoutes(out *strings.Builder, route Route, trust *ProxyTrust) {
	if len(route.Paths) == 0 {
		writeCaddyUpstream(out, "\t", route, trust, false)
		return
	}
	for i, rule := range route.Paths {
		fmt.Fprintf(out, "\t@ship_path_%d path %s %s/*\n", i, rule.Prefix, rule.Prefix)
	}
	var privateAuthPaths []string
	for _, rule := range route.Paths {
		if auth := rule.Authorization; auth != nil && auth.ForwardS3Headers && !slices.Contains(privateAuthPaths, auth.URI) {
			privateAuthPaths = append(privateAuthPaths, auth.URI)
		}
	}
	if len(privateAuthPaths) > 0 {
		out.WriteString("\t@ship_private_auth path")
		for _, path := range privateAuthPaths {
			fmt.Fprintf(out, " %s %s/*", path, path)
		}
		out.WriteByte('\n')
		for i := range s3RequiredHeaders {
			fmt.Fprintf(out, "\t@ship_s3_missing_%d not header_regexp X-Ship-S3-%d .+\n", i, i)
		}
		out.WriteString("\t@ship_s3_token header_regexp X-Ship-S3-Token .+\n")
	}
	// Caddy's usual directive sorting must not reorder these prefix rules.
	out.WriteString("\troute {\n")
	if len(privateAuthPaths) > 0 {
		out.WriteString("\t\trespond @ship_private_auth 404\n")
	}
	for i, rule := range route.Paths {
		fmt.Fprintf(out, "\t\thandle @ship_path_%d {\n\t\t\troute {\n", i)
		auth := rule.Authorization
		if auth != nil {
			writeCaddyAuthorization(out, "\t\t\t\t", *auth, trust)
		}
		if rule.StripPrefix {
			fmt.Fprintf(out, "\t\t\t\turi strip_prefix %s\n", rule.Prefix)
		}
		writeCaddyUpstream(out, "\t\t\t\t", rule.Upstream(), trust, auth != nil && auth.ForwardS3Headers)
		out.WriteString("\t\t\t}\n\t\t}\n")
	}
	out.WriteString("\t\thandle {\n")
	writeCaddyUpstream(out, "\t\t\t", route, trust, false)
	out.WriteString("\t\t}\n\t}\n")
}

func writeCaddyUpstream(out *strings.Builder, indent string, upstream Route, trust *ProxyTrust, s3 bool) {
	scheme, address := backend(upstream)
	fmt.Fprintf(out, "%sreverse_proxy %s://%s", indent, scheme, address)
	if upstream.Protocol == "grpcs" || trust != nil || s3 {
		out.WriteString(" {\n")
		if upstream.Protocol == "grpcs" {
			fmt.Fprintf(out, "%s\ttransport http {\n%s\t\tversions 2\n%s\t}\n", indent, indent, indent)
		}
		writeCaddyClientIP(out, indent+"\t", trust)
		if s3 {
			fmt.Fprintf(out, "%s\theader_up Host {upstream_hostport}\n%s\theader_up -Cookie\n", indent, indent)
		}
		fmt.Fprintf(out, "%s}", indent)
	}
	out.WriteByte('\n')
}

var s3RequiredHeaders = []string{"Authorization", "X-Amz-Date", "X-Amz-Content-Sha256"}

const s3TokenHeader = "X-Amz-Security-Token"

func writeCaddyAuthorization(out *strings.Builder, indent string, auth Authorization, trust *ProxyTrust) {
	if auth.ForwardS3Headers {
		for i := range s3RequiredHeaders {
			fmt.Fprintf(out, "%srequest_header -X-Ship-S3-%d\n", indent, i)
		}
		fmt.Fprintf(out, "%srequest_header -X-Ship-S3-Token\n", indent)
	}
	fmt.Fprintf(out, "%sforward_auth http://%s:%d {\n%s\turi %s\n", indent, auth.Service, auth.Port, indent, auth.URI)
	fmt.Fprintf(out, "%s\ttransport http {\n%s\t\tdial_timeout %ds\n%s\t\tresponse_header_timeout %ds\n%s\t}\n",
		indent, indent, auth.timeout(), indent, auth.timeout(), indent)
	if auth.ForwardS3Headers {
		fmt.Fprintf(out, "%s\tcopy_headers", indent)
		for i, header := range s3RequiredHeaders {
			fmt.Fprintf(out, " %s>X-Ship-S3-%d", header, i)
		}
		fmt.Fprintf(out, " %s>X-Ship-S3-Token\n", s3TokenHeader)
	}
	writeCaddyClientIP(out, indent+"\t", trust)
	fmt.Fprintf(out, "%s}\n", indent)
	if auth.ForwardS3Headers {
		for i, header := range s3RequiredHeaders {
			fmt.Fprintf(out, "%srespond @ship_s3_missing_%d 502\n", indent, i)
			fmt.Fprintf(out, "%srequest_header %s {http.request.header.X-Ship-S3-%d}\n%srequest_header -X-Ship-S3-%d\n", indent, header, i, indent, i)
		}
		fmt.Fprintf(out, "%srequest_header -%s\n", indent, s3TokenHeader)
		fmt.Fprintf(out, "%srequest_header @ship_s3_token %s {http.request.header.X-Ship-S3-Token}\n", indent, s3TokenHeader)
		fmt.Fprintf(out, "%srequest_header -X-Ship-S3-Token\n", indent)
	}
}

func writeCaddyClientIP(out *strings.Builder, indent string, trust *ProxyTrust) {
	if trust == nil {
		return
	}
	fmt.Fprintf(out, "%sheader_up X-Forwarded-For {client_ip}\n%sheader_up X-Real-IP {client_ip}\n", indent, indent)
	for _, header := range trust.stripHeaders() {
		fmt.Fprintf(out, "%sheader_up -%s\n", indent, header)
	}
}
