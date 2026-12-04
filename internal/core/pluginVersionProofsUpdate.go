package core

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"

	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

// PluginVersionProofsUpdateDaoChecksums reads the checksums of the versions a request names, and returns
// nothing for a version the registry lacks.
type PluginVersionProofsUpdateDaoChecksums interface {
	Exec(ctx context.Context, request *dao.PluginVersionChecksumsSelectRequest) ([]*dao.PluginVersionChecksums, error)
}

// PluginVersionProofsUpdateDaoUpdate replaces the proof of each version a request names, all of them or none,
// and returns the versions it updated.
type PluginVersionProofsUpdateDaoUpdate interface {
	Exec(ctx context.Context, request *dao.PluginVersionProofsUpdateRequest) ([]*dao.PluginVersionKey, error)
}

// errPluginProofsNotUpdated is returned by [PluginVersionProofsUpdate] when the registry updated fewer versions
// than it found for the request. No handler maps it, so it answers as a fault.
var errPluginProofsNotUpdated = errors.New("plugin proofs not updated")

// PluginVersionProofsUpdateItem is one version of a [PluginVersionProofsUpdateRequest], with the proof it
// takes.
type PluginVersionProofsUpdateItem struct {
	// Plugin is the plugin's name, a DNS label (RFC 1035).
	Plugin string `validate:"required,dns_rfc1035_label"`
	// Version is the version to sign again, as a semantic version without build metadata.
	Version string `validate:"required,pluginversion"`

	// Proof is the token the API key of the request signed for the version: a compact JWT of type "proof+jwt",
	// of 4096 characters at most. Its claims name the plugin and the version, and carry the SHA-256 of each
	// module the registry stores, in lowercase hex.
	Proof string `validate:"required,max=4096"`
}

// PluginVersionProofsUpdateRequest carries new proofs of published versions.
type PluginVersionProofsUpdateRequest struct {
	// Proofs lists the versions to sign again, 1 to 100, each once.
	Proofs []PluginVersionProofsUpdateItem `validate:"required,min=1,max=100,dive"`

	// APIKeyID is the ID of the API key that authenticated the request. The route sets it, never the caller.
	APIKeyID string `validate:"required"`
}

// PluginVersionProofsUpdate signs published versions again: it replaces the proof of each version a request
// names, and the ID of the key that signed it, with the proof of the request and the ID of its key. A
// publisher whose key leaked signs its versions with a new key this way, without publishing them again.
//
// It checks every version before it writes any, then writes all of them or none. A [FieldError] names the
// first place of the list it refuses: a version named twice, a version the registry lacks, or a proof that
// does not vouch for its version as the registry stores it. A new proof carries the checksums of the stored
// modules, so signing again changes nothing of what a version runs.
type PluginVersionProofsUpdate struct {
	daoChecksums PluginVersionProofsUpdateDaoChecksums
	daoUpdate    PluginVersionProofsUpdateDaoUpdate
	jsonKeys     PluginProofServiceJSONKeys
}

func NewPluginVersionProofsUpdate(
	daoChecksums PluginVersionProofsUpdateDaoChecksums,
	daoUpdate PluginVersionProofsUpdateDaoUpdate,
	jsonKeys PluginProofServiceJSONKeys,
) *PluginVersionProofsUpdate {
	return &PluginVersionProofsUpdate{daoChecksums: daoChecksums, daoUpdate: daoUpdate, jsonKeys: jsonKeys}
}

func (service *PluginVersionProofsUpdate) Exec(ctx context.Context, request *PluginVersionProofsUpdateRequest) error {
	ctx, span := otel.Tracer().Start(ctx, "core.PluginVersionProofsUpdate")
	defer span.End()

	span.SetAttributes(attribute.Int("plugin_proofs.count", len(request.Proofs)))

	err := validate.Struct(request)
	if err != nil {
		return otel.ReportError(span, errors.Join(err, ErrInvalidRequest))
	}

	keys, err := parsePluginProofKeys(request.Proofs)
	if err != nil {
		return otel.ReportError(span, err)
	}

	held, err := service.daoChecksums.Exec(ctx, &dao.PluginVersionChecksumsSelectRequest{Versions: keys})
	if err != nil {
		return otel.ReportError(span, fmt.Errorf("select checksums: %w", err))
	}

	checksums := lo.KeyBy(held, func(version *dao.PluginVersionChecksums) dao.PluginVersionKey {
		return version.PluginVersionKey
	})
	proofs := make([]dao.PluginVersionProofsUpdateItem, len(keys))

	for index, key := range keys {
		path := "proofs[" + strconv.Itoa(index) + "]"

		stored, published := checksums[key]
		if !published {
			return otel.ReportError(span, &FieldError{Path: path + ".version", Rule: rulePluginPublished})
		}

		err = checkPluginProof(ctx, service.jsonKeys, pluginProofOpts{
			path: path + ".proof", proof: request.Proofs[index].Proof, apiKeyID: request.APIKeyID,
			plugin: key.Plugin, version: request.Proofs[index].Version,
			uiSHA256: stored.UIChecksum, migrationSHA256: stored.MigrationChecksum,
		})
		if err != nil {
			return otel.ReportError(span, err)
		}

		proofs[index] = dao.PluginVersionProofsUpdateItem{PluginVersionKey: key, Proof: request.Proofs[index].Proof}
	}

	updated, err := service.daoUpdate.Exec(ctx, &dao.PluginVersionProofsUpdateRequest{
		APIKeyID: request.APIKeyID,
		Proofs:   proofs,
	})
	if err != nil {
		return otel.ReportError(span, fmt.Errorf("update proofs: %w", err))
	}

	// Nothing deletes a version, so the registry still holds each version the check found. The statement
	// writes nothing unless it holds them all.
	if len(updated) != len(proofs) {
		return otel.ReportError(span, fmt.Errorf(
			"%w: %d of %d versions", errPluginProofsNotUpdated, len(updated), len(proofs),
		))
	}

	return nil
}

// parsePluginProofKeys returns the key of each version of a list, in its order. It returns a [FieldError] at
// the place of a version an earlier place names.
func parsePluginProofKeys(proofs []PluginVersionProofsUpdateItem) ([]dao.PluginVersionKey, error) {
	keys := make([]dao.PluginVersionKey, len(proofs))
	seen := make(map[dao.PluginVersionKey]struct{}, len(proofs))

	for index, item := range proofs {
		key, err := parsePluginVersion(item.Version)
		if err != nil {
			return nil, err
		}

		key.Plugin = item.Plugin

		if _, twice := seen[key]; twice {
			return nil, &FieldError{Path: "proofs[" + strconv.Itoa(index) + "]", Rule: ruleUnique}
		}

		seen[key] = struct{}{}
		keys[index] = key
	}

	return keys, nil
}
