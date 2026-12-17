package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"

	"thetherian/internal/config"
	"thetherian/internal/webtls"
)

func run(args []string, output io.Writer) error {
	settings, err := config.Load()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("webtls-renew", flag.ContinueOnError)
	flags.SetOutput(output)
	dir := flags.String("dir", settings.WebTLSDir, "web TLS directory (WEB_TLS_DIR; default: webtls beside DB_PATH)")
	names := flags.String("names", strings.Join(settings.WebTLSNames, ","), "comma-separated DNS names and IP addresses (WEB_TLS_NAMES)")
	origin := flags.String("browser-origin", settings.BrowserOrigin, "primary browser origin; its hostname is included (BROWSER_ORIGIN)")
	flags.Usage = func() {
		fmt.Fprintln(output, "Usage: webtls-renew [-dir directory] [-names names] [-browser-origin origin]")
		fmt.Fprintln(output, "Explicitly replace an existing intact self-signed web certificate. Stop the server and serialize certificate changes first.")
		fmt.Fprintln(output, "Use the server's environment or matching flags; BROWSER_ORIGINS does not add SANs. Restart the server afterwards.")
		fmt.Fprintln(output, "The new certificate and key require clients to trust the new certificate again.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments; use -help for usage")
	}
	primaryOrigin, err := url.Parse(*origin)
	if err != nil {
		return fmt.Errorf("parse browser origin: %w", err)
	}
	if primaryOrigin.Scheme != "https" || primaryOrigin.Host == "" || primaryOrigin.Hostname() == "" || primaryOrigin.User != nil || primaryOrigin.Path != "" || primaryOrigin.RawQuery != "" || primaryOrigin.Fragment != "" || primaryOrigin.ForceQuery || primaryOrigin.Opaque != "" || primaryOrigin.String() != *origin {
		return errors.New("browser origin must be an HTTPS origin without credentials, path, query, or fragment")
	}
	options := webtls.Options{}
	seen := make(map[string]bool)
	for _, value := range append(strings.Split(*names, ","), primaryOrigin.Hostname()) {
		name := strings.TrimSpace(value)
		if ip := net.ParseIP(name); ip != nil {
			name = ip.String()
			if !seen[name] {
				options.IPAddresses = append(options.IPAddresses, ip)
			}
		} else {
			name = strings.ToLower(name)
			if !seen[name] {
				options.DNSNames = append(options.DNSNames, name)
			}
		}
		seen[name] = true
	}
	if _, err := webtls.Renew(*dir, options); err != nil {
		return fmt.Errorf("renew web TLS certificate: %w", err)
	}
	fmt.Fprintln(output, "Web certificate renewed. Restart the server and update client trust.")
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
