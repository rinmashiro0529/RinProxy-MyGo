package domain

import "time"

type ErrorKind string
type Layer string

const (
	Local                    Layer     = "local"
	Management               Layer     = "management"
	Upstream                 Layer     = "upstream"
	CAPResource              Layer     = "capResource"
	InvalidServer            ErrorKind = "invalidServer"
	InvalidCredential        ErrorKind = "invalidCredential"
	SecureStorageFailure     ErrorKind = "secureStorageFailure"
	SecureStorageUnavailable ErrorKind = "secureStorageUnavailable"
	ManagementUnauthorized   ErrorKind = "managementUnauthorized"
	ManagementForbidden      ErrorKind = "managementForbidden"
	UpstreamUnauthorized     ErrorKind = "upstreamUnauthorized"
	UpstreamFailure          ErrorKind = "upstreamFailure"
	RateLimited              ErrorKind = "rateLimited"
	RedirectRefused          ErrorKind = "redirectRefused"
	EndpointUnavailable      ErrorKind = "endpointUnavailable"
	RequestRejected          ErrorKind = "requestRejected"
	ResourceRejected         ErrorKind = "resourceRejected"
	ResponseTooLarge         ErrorKind = "responseTooLarge"
	InvalidResponse          ErrorKind = "invalidResponse"
	Timeout                  ErrorKind = "timeout"
	Network                  ErrorKind = "network"
	Cancelled                ErrorKind = "cancelled"
	AccountNotFound          ErrorKind = "accountNotFound"
	UnsupportedProvider      ErrorKind = "unsupportedProvider"
	AccountDisabled          ErrorKind = "accountDisabled"
	LegacyV0UpgradeRequired  ErrorKind = "legacyV0UpgradeRequired"
)

var ErrLegacyV0UpgradeRequired = &CPAError{
	Kind:  LegacyV0UpgradeRequired,
	Layer: Management,
}

type LegacyV0UpgradeRequiredError struct {
	ServerVersion string
	StatusCode    int
}

func NewLegacyV0UpgradeRequiredError(serverVersion string, statusCode int) error {
	return &LegacyV0UpgradeRequiredError{
		ServerVersion: serverVersion,
		StatusCode:    statusCode,
	}
}

func (e *LegacyV0UpgradeRequiredError) Error() string {
	if e != nil && e.ServerVersion != "" {
		return string(LegacyV0UpgradeRequired) + ": " + e.ServerVersion
	}
	return string(LegacyV0UpgradeRequired)
}

func (e *LegacyV0UpgradeRequiredError) Unwrap() error {
	code := 0
	if e != nil {
		code = e.StatusCode
	}
	return &CPAError{
		Kind:       LegacyV0UpgradeRequired,
		Layer:      Management,
		StatusCode: code,
	}
}

func (e *LegacyV0UpgradeRequiredError) Is(target error) bool {
	return target == ErrLegacyV0UpgradeRequired
}

func IsLegacyV0UpgradeRequired(err error) (serverVersion string, ok bool) {
	if err == nil {
		return "", false
	}
	var typed *LegacyV0UpgradeRequiredError
	if asLegacy(err, &typed) {
		return typed.ServerVersion, true
	}
	var cpaErr *CPAError
	if asCPA(err, &cpaErr) && cpaErr.Kind == LegacyV0UpgradeRequired {
		return "", true
	}
	return "", false
}

type CPAError struct {
	Kind       ErrorKind
	Layer      Layer
	StatusCode int // Zero when no validated HTTP status is available.
	RetryAt    *time.Time
}

func (e *CPAError) Error() string {
	switch e.Kind {
	case InvalidServer, InvalidCredential, SecureStorageFailure, SecureStorageUnavailable, ManagementUnauthorized, ManagementForbidden, UpstreamUnauthorized, UpstreamFailure, RateLimited, RedirectRefused, EndpointUnavailable, RequestRejected, ResourceRejected, ResponseTooLarge, InvalidResponse, Timeout, Network, Cancelled, AccountNotFound, UnsupportedProvider, AccountDisabled, LegacyV0UpgradeRequired:
		return string(e.Kind)
	default:
		return "CPA error"
	}
}

func (e *CPAError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	t, ok := target.(*CPAError)
	if !ok || t == nil || t.Kind == "" {
		return false
	}
	return e.Kind == t.Kind && (t.Layer == "" || e.Layer == t.Layer)
}

func asLegacy(err error, target **LegacyV0UpgradeRequiredError) bool {
	for err != nil {
		if v, ok := err.(*LegacyV0UpgradeRequiredError); ok {
			*target = v
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			break
		}
		err = u.Unwrap()
	}
	return false
}

func asCPA(err error, target **CPAError) bool {
	for err != nil {
		if v, ok := err.(*CPAError); ok {
			*target = v
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			break
		}
		err = u.Unwrap()
	}
	return false
}

func localError(k ErrorKind) error { return &CPAError{Kind: k, Layer: Local} }
