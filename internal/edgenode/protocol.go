// Package edgenode connects a computer that is not a Kubernetes cluster to a
// relay, and forwards only the services that both its owner and the network
// operator approved. The computer always dials out, so it works behind NAT.
package edgenode

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	enrollALPN  = "among-clusters-node-enroll/1"
	sessionALPN = "among-clusters-node/1"
	askALPN     = "among-clusters-node-ask/1"
	// moveALPN is a second connection of a computer that is already connected. It
	// takes over with its first report, and what the first one carries may finish.
	moveALPN = "among-clusters-node-move/1"

	maxMessage   = 64 << 10
	maxShares    = 32
	invitePrefix = "amn1."

	streamAccepted byte = 1
	streamRefused  byte = 0

	closeNormal     quic.ApplicationErrorCode = 0
	closeSuperseded quic.ApplicationErrorCode = 2
	closeRevoked    quic.ApplicationErrorCode = 3
)

var namePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$`)

func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("name %q must be 1-40 lowercase letters, digits or hyphens", name)
	}
	return nil
}

// Invite carries everything a computer needs to reach and authenticate the
// relay. Trusting only the enclosed relay CA means no public domain or web certificate is used.
type Invite struct {
	Node      string    `json:"node"`
	Endpoints []string  `json:"endpoints"`
	Authority []byte    `json:"authority"` // relay CA certificate, DER
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (i Invite) Encode() (string, error) {
	raw, err := json.Marshal(i)
	if err != nil {
		return "", err
	}
	return invitePrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

func ParseInvite(value string) (Invite, error) {
	var invite Invite
	encoded, ok := strings.CutPrefix(strings.TrimSpace(value), invitePrefix)
	if !ok {
		return invite, errors.New("this is not an invitation code: it must start with " + invitePrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(raw, &invite) != nil {
		return invite, errors.New("the invitation code is incomplete or damaged; copy it again")
	}
	if ValidName(invite.Node) != nil || len(invite.Endpoints) == 0 || len(invite.Authority) == 0 || invite.Token == "" {
		return invite, errors.New("the invitation code is missing required fields")
	}
	return invite, nil
}

// Share is one local service the computer's owner agreed to offer.
type Share struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// ParseTarget accepts a port, or a literal IP and port. Names are rejected so a
// later DNS change cannot move an approved share. Public addresses are always
// rejected: an edge node offers its own services and is never an internet exit.
func ParseTarget(value string, allowLAN bool) (string, error) {
	if port, err := strconv.ParseUint(value, 10, 16); err == nil && port > 0 {
		return net.JoinHostPort("127.0.0.1", strconv.FormatUint(port, 10)), nil
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return "", errors.New("target must be a port such as 3000, or an IP and port such as 127.0.0.1:3000")
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	address, err := netip.ParseAddr(host)
	if err != nil || address.Zone() != "" {
		return "", errors.New("target host must be a literal IP address or localhost")
	}
	address = address.Unmap()
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", errors.New("target port must be between 1 and 65535")
	}
	switch {
	case address.IsLoopback():
	case address.IsPrivate():
		if !allowLAN {
			return "", errors.New("this target is another device on the local network; repeat with --allow-lan only if its owner agrees")
		}
	default:
		return "", errors.New("target must be this computer or a private network address; internet addresses are never forwarded")
	}
	return net.JoinHostPort(address.String(), strconv.FormatUint(number, 10)), nil
}

var sensitivePorts = map[string]string{
	"22": "SSH remote login", "23": "Telnet", "135": "Windows RPC", "139": "Windows file sharing",
	"445": "Windows file sharing", "548": "Mac file sharing", "2375": "Docker control", "2376": "Docker control",
	"3389": "Windows remote desktop", "5900": "screen sharing", "5985": "Windows remote management",
	"5986": "Windows remote management", "6443": "Kubernetes control", "9222": "browser remote debugging",
	"10250": "Kubernetes node control",
}

// SensitiveService names the control a target would hand over, if any.
func SensitiveService(target string) string {
	_, port, err := net.SplitHostPort(target)
	if err != nil {
		return ""
	}
	return sensitivePorts[port]
}

type enrollRequest struct {
	Token     string `json:"token"`
	PublicKey []byte `json:"publicKey"`
}
type enrollResponse struct {
	Error          string `json:"error,omitempty"`
	CertificatePEM []byte `json:"certificatePem,omitempty"`
}

// syncRequest is both the heartbeat and the full current list of shares.
type syncRequest struct {
	Shares   []Share `json:"shares"`
	Platform string  `json:"platform"`
	Version  string  `json:"version"`
	Renew    bool    `json:"renew,omitempty"`
	// Down names shares whose service did not answer on this computer.
	Down []string `json:"down,omitempty"`
	// Trial only asks for an answer, to see whether a second connection is steady.
	Trial bool `json:"trial,omitempty"`
}
type syncResponse struct {
	Error          string        `json:"error,omitempty"`
	Shares         []ShareStatus `json:"shares"`
	CertificatePEM []byte        `json:"certificatePem,omitempty"`
	// Endpoints are the relay's current addresses, for computers invited earlier.
	Endpoints []string `json:"endpoints,omitempty"`
	// MayPublish tells the owner that the operator lets them open pages to everyone.
	MayPublish bool `json:"mayPublish,omitempty"`
	// MayLook tells the owner that the operator shows them the state of the network.
	MayLook bool `json:"mayLook,omitempty"`
}

// ShareStatus is what the relay tells the computer about one of its shares.
type ShareStatus struct {
	Name      string     `json:"name"`
	State     string     `json:"state"` // pending or approved
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Access    string     `json:"access,omitempty"`
	// People lists who may open an approved page, so its owner knows too.
	People []PersonStatus `json:"people,omitempty"`
	Public *PublicStatus  `json:"public,omitempty"` // set while everyone can open it
}

type PersonStatus struct {
	Name     string     `json:"name"`
	Watching bool       `json:"watching"`
	LastSeen *time.Time `json:"lastSeen,omitempty"`
}

func writeMessage(w io.Writer, value any) error { return json.NewEncoder(w).Encode(value) }
func readMessage(r io.Reader, value any) error {
	return json.NewDecoder(io.LimitReader(r, maxMessage)).Decode(value)
}
