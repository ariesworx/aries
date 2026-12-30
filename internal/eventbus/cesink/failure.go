package cesink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
)

// failureOf is why a POST that got no answer failed, one of
// [Failures], read from err's types alone and never from its text,
// which may quote the target (rule 2). err is not nil.
//
// A name that does not resolve is dns even when the lookup timed out,
// and a connection not made is dial even when it timed out: both say
// where to look. timeout is a deadline or a timeout past the dial, a
// target that answers too slowly.
func failureOf(err error) string {
	var (
		verify   *tls.CertificateVerificationError
		unknown  x509.UnknownAuthorityError
		invalid  x509.CertificateInvalidError
		hostname x509.HostnameError
		alert    tls.AlertError
		record   tls.RecordHeaderError
		dns      *net.DNSError
		op       *net.OpError
		nerr     net.Error
	)
	switch {
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &hostname),
		errors.As(err, &alert), errors.As(err, &record):
		return FailureTLS
	case errors.As(err, &dns):
		return FailureDNS
	case errors.As(err, &op) && op.Op == "dial":
		return FailureDial
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &nerr) && nerr.Timeout():
		return FailureTimeout
	default:
		return FailureOther
	}
}

// noAnswer is events.post_failed's reason for a POST's last try: why
// it got no answer, or "" when err is nil and the target answered.
func noAnswer(err error) string {
	if err == nil {
		return ""
	}
	return failureOf(err)
}

// unverified reports whether err is the target's certificate failing
// verification: not trusted, invalid or for another host. Another
// failure of the TLS handshake is retried as any no answer is.
func unverified(err error) bool {
	var (
		verify   *tls.CertificateVerificationError
		unknown  x509.UnknownAuthorityError
		invalid  x509.CertificateInvalidError
		hostname x509.HostnameError
	)
	return errors.As(err, &verify) || errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &hostname)
}
