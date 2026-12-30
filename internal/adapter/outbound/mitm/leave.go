package mitm

// What `9flow-go uninstall` needs to know about the proxy, without a gateway.

func offline(dataDir string) *Manager { return &Manager{dir: Dir(dataDir), sys: newSystem()} }

// InUse reports whether the proxy of this data folder runs.
func InUse(dataDir string) bool { return offline(dataDir).savedPID() != 0 }

// CertTrusted reports whether this computer trusts the proxy's certificate.
func CertTrusted(dataDir string) bool {
	m := offline(dataDir)
	return m.sys.certInstalled(m.dir.rootCert())
}

// NeedsPassword reports whether RemoveCert needs the user's sudo password.
func NeedsPassword() bool { return newSystem().needsPassword() }

// RemoveCert takes the certificate out of the trusted ones.
func RemoveCert(dataDir, password string) error {
	m := offline(dataDir)
	return m.sys.uninstallCert(password, m.dir.rootCert())
}

// Redirected lists the tools whose hosts this computer sends to itself. Only
// while the proxy runs can they reach their servers.
func Redirected() []string {
	var out []string
	on := newSystem().dnsStatus()
	for _, t := range tools {
		if on[t] {
			out = append(out, t)
		}
	}
	return out
}
