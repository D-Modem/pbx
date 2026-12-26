package sip

import (
	"cmp"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"

	"github.com/D-Modem/pbx/system/qos"
)

// TLSConfig is the SIP over TLS socket. Trunks of cloud phone systems
// (Microsoft Teams Direct Routing, Zoom Phone BYOC) connect to D-PBX
// on it. See docs/teams.md.
type TLSConfig struct {
	Port    int    `json:"port"`     // the TCP port on the address of each UDP socket; default 5061
	TLSCert string `json:"tls_cert"` // a PEM certificate file (with the chain)
	TLSKey  string `json:"tls_key"`  // the PEM private key file of tls_cert
	ACME    bool   `json:"acme"`     // use the certificate of "acme", in place of tls_cert and tls_key
}

// certFunc gives the certificate of a TLS socket.
type certFunc func(*tls.ClientHelloInfo) (*tls.Certificate, error)

// certSource returns the certificate of a socket: from the files, or
// the certificate of "acme". It returns nil if the socket has none.
//
//   - what: the name of the setting, for the errors.
//   - cert, key: the PEM files; both or none.
//   - acme: use the certificate of "acme".
func (c *Channel) certSource(what, cert, key string, acme bool) (certFunc, error) {
	if (cert == "") != (key == "") {
		return nil, fmt.Errorf("%s: give tls_cert and tls_key together", what)
	}
	switch {
	case acme && cert != "":
		return nil, fmt.Errorf("%s: give acme or tls_cert, not both", what)
	case acme:
		if c.certs == nil {
			return nil, fmt.Errorf("%s: acme needs \"acme\" in the configuration", what)
		}
		return c.certs.GetCertificate, nil
	case cert != "":
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		return func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &pair, nil }, nil
	}
	return nil, nil
}

// tlsSocket gives the TLS socket to the UDP endpoints: the same IP
// address, and the port of Config.TLS. It does nothing if there is no
// TLS socket.
//
//   - specs: the endpoints. Their tlsAddr and getCert change.
func (c *Channel) tlsSocket(specs []endpointSpec) error {
	t := c.cfg.TLS
	if t == nil {
		return nil
	}
	get, err := c.certSource("tls", t.TLSCert, t.TLSKey, t.ACME)
	if err != nil {
		return err
	}
	if get == nil {
		return fmt.Errorf("tls: give tls_cert and tls_key, or acme")
	}
	c.clientCert = get
	port := strconv.Itoa(cmp.Or(t.Port, 5061))
	for i := range specs {
		host, _, err := net.SplitHostPort(specs[i].addr)
		if err != nil {
			return fmt.Errorf("tls: %w", err)
		}
		specs[i].tlsAddr, specs[i].getCert = net.JoinHostPort(host, port), get
	}
	return nil
}

// listenTLS opens the TLS socket of an endpoint. It asks for the
// certificate of the client, because Microsoft Teams uses mutual TLS,
// but it does not need one: the address of a trunk is the check.
//
//   - addr: the TCP address of the socket.
//   - get: gives the certificate of the server.
//   - dscp: the DSCP mark of the accepted connections.
func (ep *endpoint) listenTLS(addr string, get certFunc, dscp int) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	ep.tlsPort = ln.Addr().(*net.TCPAddr).Port
	ep.tlsLn = tls.NewListener(qos.Listener{Listener: ln, DSCP: dscp},
		&tls.Config{GetCertificate: get, ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12})
	return nil
}
