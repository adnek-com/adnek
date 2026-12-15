//go:build integration

package clickhouse

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
)

// tlsConfig turns on ClickHouse's native TLS port with the test's certificate.
const tlsConfig = `<clickhouse>
    <tcp_port_secure>9440</tcp_port_secure>
    <openSSL><server>
        <certificateFile>/etc/clickhouse-server/tls/server.crt</certificateFile>
        <privateKeyFile>/etc/clickhouse-server/tls/server.key</privateKeyFile>
        <verificationMode>none</verificationMode>
        <loadDefaultCAFile>false</loadDefaultCAFile>
    </server></openSSL>
</clickhouse>`

// D-04: a managed or hardened ClickHouse over TLS (docs/install/kubernetes-helm.md "A managed ClickHouse service, over
// TLS"): adnek migrates and writes through clickhouse://...:9440/adnek?secure=true; the certificate is verified (a
// private CA via SSL_CERT_FILE, checked on Linux where Go reads it), and skip_verify=true is the only way around it.
func TestTLS(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	p, err := testcontainers.NewDockerProvider() // the address the test reaches the container on goes into the certificate
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	daemon, err := p.DaemonHost(ctx)
	if err != nil {
		t.Fatal(err)
	}
	writeTestPKI(t, dir, daemon)
	if err := os.WriteFile(filepath.Join(dir, "tls.xml"), []byte(tlsConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	file := func(name, to string) testcontainers.ContainerFile {
		return testcontainers.ContainerFile{HostFilePath: filepath.Join(dir, name), ContainerFilePath: to, FileMode: 0o644}
	}
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"),
		testcontainers.WithExposedPorts("9440/tcp"),
		testcontainers.WithFiles(file("server.crt", "/etc/clickhouse-server/tls/server.crt"),
			file("server.key", "/etc/clickhouse-server/tls/server.key"),
			file("tls.xml", "/etc/clickhouse-server/config.d/tls.xml")))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ctr.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := ctr.MappedPort(ctx, "9440/tcp")
	if err != nil {
		t.Fatal(err)
	}
	url := "clickhouse://adnek:adnek@" + net.JoinHostPort(host, port.Port()) + "/adnek?secure=true"

	// Verified: on Linux the private CA comes in through SSL_CERT_FILE, as documented (Go reads it once, on the first
	// verification of the process, so set it before). Elsewhere the CA is in no trust store, so the connection fails.
	if runtime.GOOS == "linux" {
		t.Setenv("SSL_CERT_FILE", filepath.Join(dir, "ca.crt"))
		db, err := Open(ctx, url)
		if err != nil {
			t.Fatalf("verified TLS with SSL_CERT_FILE: %v", err)
		}
		_ = db.Close()
	} else if db, err := Open(ctx, url); err == nil {
		_ = db.Close()
		t.Fatal("a certificate from an unknown CA was accepted")
	} else if !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("want a certificate error, got %v", err)
	}

	// skip_verify: TLS without verification (tests only); proves the secure port speaks the native protocol.
	db, err := Open(ctx, url+"&skip_verify=true")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(ctx, url+"&skip_verify=true"); err != nil {
		t.Fatalf("migrate over TLS: %v", err)
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database = 'adnek' AND name = 'events'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("events table over TLS: %d, %v", n, err)
	}
}

// writeTestPKI writes a CA (ca.crt) and a server certificate for host, localhost and 127.0.0.1 signed by it (server.crt,
// server.key) into dir.
func writeTestPKI(t *testing.T, dir, host string) {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	caKey, srvKey := key(), key()
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "adnek test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	srv := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		srv.IPAddresses = append(srv.IPAddresses, ip)
	} else {
		srv.DNSNames = append(srv.DNSNames, host)
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srv, ca, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	srvKeyDER, err := x509.MarshalPKCS8PrivateKey(srvKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"ca.crt":     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		"server.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}),
		"server.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: srvKeyDER}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
