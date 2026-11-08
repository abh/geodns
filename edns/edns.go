// Package edns provides function useful for adding/inspecting OPT records to/in messages.
package edns

import (
	"errors"
	"sync"

	dns "codeberg.org/miekg/dns"
	"codeberg.org/miekg/dns/dnsutil"
)

// HasEDNS reports whether the message carried an OPT RR. When unpacking a
// message with an OPT RR, dns.Msg.UDPSize is set to at least dns.MinMsgSize.
func HasEDNS(m *dns.Msg) bool {
	return m.UDPSize != 0
}

// Options returns the EDNS0 options from the Pseudo section of the message.
func Options(m *dns.Msg) []dns.EDNS0 {
	var opts []dns.EDNS0
	for _, rr := range m.Pseudo {
		if e, ok := rr.(dns.EDNS0); ok {
			opts = append(opts, e)
		}
	}
	return opts
}

var sup = &supported{m: make(map[uint16]struct{})}

type supported struct {
	m map[uint16]struct{}
	sync.RWMutex
}

// SetSupportedOption adds a new supported option the set of EDNS0 options that we support. Plugins typically call
// this in their setup code to signal support for a new option.
// By default we support:
// dns.CodeNSID, dns.CodeEXPIRE, dns.CodeCOOKIE, dns.CodeTCPKEEPALIVE, dns.CodePADDING. These
// values are not in this map and checked directly in the server.
func SetSupportedOption(option uint16) {
	sup.Lock()
	sup.m[option] = struct{}{}
	sup.Unlock()
}

// SupportedOption returns true if the option code is supported as an extra EDNS0 option.
func SupportedOption(option uint16) bool {
	sup.RLock()
	_, ok := sup.m[option]
	sup.RUnlock()
	return ok
}

// NewReply creates a reply that can carry EDNS options selected by the caller.
func NewReply(req *dns.Msg) *dns.Msg {
	return dnsutil.SetReply(&dns.Msg{
		MsgHeader: dns.MsgHeader{
			ID:               req.ID,
			Opcode:           req.Opcode,
			RecursionDesired: req.RecursionDesired,
			CheckingDisabled: req.CheckingDisabled,
			Security:         req.Security,
		},
		Question: req.Question,
	})
}

// Version checks the EDNS version in the request. If error
// is nil everything is OK and we can invoke the plugin. If non-nil, the
// returned Msg is valid to be returned to the client (and should). For some
// reason this response should not contain a question RR in the question section.
func Version(req *dns.Msg) (*dns.Msg, error) {
	if !HasEDNS(req) || req.Version == 0 {
		return nil, nil
	}
	m := NewReply(req)
	// zero out question section, wtf.
	m.Question = nil

	// An extended rcode makes the packer emit an OPT RR (with version 0).
	m.Rcode = dns.RcodeBadVers

	return m, errors.New("EDNS0 BADVERS")
}

// Size returns a normalized size based on proto.
func Size(proto string, size uint16) uint16 {
	if proto == "tcp" {
		return dns.MaxMsgSize
	}
	if size < dns.MinMsgSize {
		return dns.MinMsgSize
	}
	return size
}

/*

The below wasn't from the edns package

*/

// SetSizeAndDo sets the EDNS0 fields on m to reflect the intent from req and
// copies the supported EDNS0 options from req into m. It returns the options
// added to m, or nil if req didn't use EDNS0.
func SetSizeAndDo(req, m *dns.Msg) []dns.EDNS0 {
	if !HasEDNS(req) {
		return nil
	}

	m.Version = 0
	m.UDPSize = req.UDPSize
	m.Flags = 0
	m.CompactAnswers = false
	m.Delegation = false
	m.Security = req.Security

	opts := SupportedOptions(Options(req))
	for _, o := range opts {
		m.Pseudo = append(m.Pseudo, o)
	}
	return opts
}

func SupportedOptions(o []dns.EDNS0) []dns.EDNS0 {
	supported := make([]dns.EDNS0, 0, 3)
	// For as long as possible try avoid looking up in the map, because that need an Rlock.
	for _, opt := range o {
		switch code := dns.RRToCode(opt); code {
		case dns.CodeNSID:
			fallthrough
		case dns.CodeCOOKIE:
			fallthrough
		case dns.CodeSUBNET:
			supported = append(supported, opt)
		default:
			if SupportedOption(code) {
				supported = append(supported, opt)
			}
		}
	}
	return supported
}
