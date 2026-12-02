package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"

	"github.com/a-novel-kit/golib/otel"
)

// PluginProofServiceJSONKeys verifies a proof through JSON Keys, which serves the API key that signed it, and
// decodes its claims. A proof it refuses fails with an error matching [servicejsonkeys.ErrTokenRejected].
// servicejsonkeys.APIKeyVerifier satisfies it, so the method keeps that published client's name instead of
// Exec. Every service that stores a proof takes it for [checkPluginProof].
//
// nosemgrep: a-novel-dep-interface-method-must-be-exec
type PluginProofServiceJSONKeys interface {
	VerifyProof(
		ctx context.Context, req *servicejsonkeys.VerifyProofRequest,
	) (*servicejsonkeys.APIKeyProof, error)
}

// pluginProofClaims are the claims the proof of a version adds to the registered ones, which JSON Keys checks.
type pluginProofClaims struct {
	// Plugin and Version name the version the proof vouches for.
	Plugin  string `json:"plugin"`
	Version string `json:"version"`

	// UISHA256 is the SHA-256 of the UI module, in lowercase hex.
	UISHA256 string `json:"uiSHA256"` //nolint:tagliatelle // The proof names the claim.
	// MigrationSHA256 is the SHA-256 of the migration module, in lowercase hex. The proof of a version
	// without a migration leaves it out.
	MigrationSHA256 *string `json:"migrationSHA256"` //nolint:tagliatelle // The proof names the claim.
}

// pluginProofOpts holds a proof, and names the version it must vouch for.
type pluginProofOpts struct {
	// path locates the proof in the body of the request.
	path string
	// proof is the proof to check, a compact JWT.
	proof string
	// apiKeyID is the ID of the API key that authenticated the request.
	apiKeyID string

	plugin  string
	version string

	// uiSHA256 is the SHA-256 of the UI module of the version, in lowercase hex.
	uiSHA256 string
	// migrationSHA256 is the SHA-256 of the migration module of the version, in lowercase hex. Nil when the
	// version ships none.
	migrationSHA256 *string
}

// checkPluginProof returns a [FieldError] at the path of the proof unless the proof vouches for its version:
// the API key of the request signed it, for this plugin, this version and the digests of its modules. JSON
// Keys failing returns an error that names no field.
func checkPluginProof(ctx context.Context, jsonKeys PluginProofServiceJSONKeys, opts pluginProofOpts) error {
	ctx, span := otel.Tracer().Start(ctx, "core.checkPluginProof")
	defer span.End()

	var claims pluginProofClaims

	proof, err := jsonKeys.VerifyProof(ctx, &servicejsonkeys.VerifyProofRequest{Proof: opts.proof, Claims: &claims})
	if errors.Is(err, servicejsonkeys.ErrTokenRejected) {
		err = errors.Join(err, &FieldError{Path: opts.path, Rule: rulePluginProof})
	}

	if err != nil {
		return otel.ReportError(span, fmt.Errorf("verify proof: %w", err))
	}

	mismatch := pluginProofMismatch(proof.KeyID, &claims, opts)
	if mismatch != "" {
		return otel.ReportError(span, fmt.Errorf("%w: %s", &FieldError{Path: opts.path, Rule: rulePluginProof}, mismatch))
	}

	return nil
}

// pluginProofMismatch says how a proof JSON Keys verified differs from the version it must vouch for: the
// key that signed it, then its claims, which name each module by its SHA-256. It returns an empty string
// when the proof vouches for the version.
func pluginProofMismatch(keyID string, claims *pluginProofClaims, opts pluginProofOpts) string {
	switch {
	case keyID != opts.apiKeyID:
		return "another api key than the request's signed it"
	case claims.Plugin != opts.plugin:
		return "it names another plugin"
	case claims.Version != opts.version:
		return "it names another version"
	case claims.UISHA256 != opts.uiSHA256:
		return "it carries another digest of the ui module"
	case opts.migrationSHA256 == nil && claims.MigrationSHA256 != nil:
		return "it carries the digest of a migration module the version lacks"
	case opts.migrationSHA256 != nil && lo.FromPtr(claims.MigrationSHA256) != *opts.migrationSHA256:
		return "it carries another digest of the migration module, or none"
	default:
		return ""
	}
}
