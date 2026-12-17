package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thetherian/internal/pki"
)

type values []string

func (items *values) String() string { return strings.Join(*items, ",") }
func (items *values) Set(value string) error {
	*items = append(*items, value)
	return nil
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("pki-init", flag.ContinueOnError)
	flags.SetOutput(output)
	dir := flags.String("dir", "", "persistent private PKI directory")
	export := flags.String("ca-export", "", "new file for the public CA certificate")
	exportOnly := flags.Bool("export-only", false, "export an existing CA without changing the PKI")
	renewServer := flags.Bool("renew-server", false, "renew an existing server certificate without changing the CA")
	var names, addresses values
	flags.Var(&names, "dns", "server DNS SAN (repeatable)")
	flags.Var(&addresses, "ip", "server IP SAN (repeatable)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	exportSpecified := false
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "ca-export" {
			exportSpecified = true
		}
	})
	if *dir == "" || flags.NArg() != 0 ||
		(*renewServer && (*exportOnly || exportSpecified || len(names)+len(addresses) == 0)) ||
		(!*renewServer && (*export == "" || (*exportOnly && len(names)+len(addresses) != 0) || (!*exportOnly && len(names)+len(addresses) == 0))) {
		return errors.New("specify -dir and either -renew-server with -dns or -ip and no -ca-export, or -ca-export with -export-only or -dns or -ip")
	}
	ipAddresses := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		ip := net.ParseIP(address)
		if ip == nil {
			return fmt.Errorf("invalid IP SAN %q", address)
		}
		ipAddresses = append(ipAddresses, ip)
	}
	privateDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if *renewServer {
		authority, err := pki.Open(privateDir)
		if err != nil {
			return fmt.Errorf("open existing CA: %w", err)
		}
		if _, err := os.Lstat(filepath.Join(privateDir, "server.pem")); err != nil {
			return fmt.Errorf("inspect existing server certificate: %w", err)
		}
		if _, err := authority.IssueServer(names, ipAddresses, 365*24*time.Hour); err != nil {
			return fmt.Errorf("renew server certificate: %w", err)
		}
		fmt.Fprintln(output, "Server certificate renewed.")
		return nil
	}
	exportPath, err := filepath.Abs(*export)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(privateDir, exportPath)
	if err != nil || relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))) {
		return errors.New("CA export must be outside the private PKI directory")
	}
	exportFile, err := os.OpenFile(exportPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("create CA export: %w", err)
	}
	complete := false
	defer func() {
		_ = exportFile.Close()
		if !complete {
			_ = os.Remove(exportPath)
		}
	}()
	var authority *pki.Authority
	if *exportOnly {
		authority, err = pki.Open(privateDir)
		if err != nil {
			return fmt.Errorf("open existing CA: %w", err)
		}
	} else {
		authority, err = pki.Init(privateDir, 10*365*24*time.Hour)
		if err != nil {
			return fmt.Errorf("initialize CA: %w", err)
		}
		if _, err := authority.IssueServer(names, ipAddresses, 365*24*time.Hour); err != nil {
			return fmt.Errorf("issue server certificate; inspect the initialized PKI directory before retrying: %w", err)
		}
	}
	if _, err := exportFile.Write(authority.CAPEM()); err != nil {
		return fmt.Errorf("write CA export: %w", err)
	}
	if err := exportFile.Close(); err != nil {
		return fmt.Errorf("close CA export: %w", err)
	}
	complete = true
	fmt.Fprintln(output, "CA exported; transfer it over an authenticated channel.")
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
