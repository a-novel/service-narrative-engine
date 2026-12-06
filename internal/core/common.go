package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/samber/lo"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"

	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

const (
	// ProjectBytesMax caps the UTF-8 bytes a project stores: its own fields, and every row it holds, which are
	// its instances, each with its content and its links.
	ProjectBytesMax = 16 << 20
	// ProjectsPerOwnerMax caps the projects a user owns. Each holds at most [ProjectBytesMax], so an account
	// stores 1.6 GiB at most. A writer keeps a handful of novels, and 100 leaves room for drafts and copies.
	ProjectsPerOwnerMax = 100
)

var (
	// ErrProjectNotFound is returned when no project has the ID, or another user owns it.
	ErrProjectNotFound = dao.ErrProjectNotFound
	// ErrProjectLogoNotFound is returned when the project holds no logo.
	ErrProjectLogoNotFound = errors.New("project logo not found")
	// ErrProjectBudget is returned by a write that would bring a project past [ProjectBytesMax] stored bytes.
	ErrProjectBudget = errors.New("project budget reached")
	// ErrProjectsFull is returned by [ProjectCreate] when the user already owns [ProjectsPerOwnerMax]
	// projects.
	ErrProjectsFull = errors.New("projects full")
	// ErrInstanceNotFound is returned when the project holds no instance with the ID.
	ErrInstanceNotFound = dao.ErrInstanceNotFound
	// ErrInstanceStale is returned by [InstanceContentUpdate] when the instance changed since the caller read
	// it. The write changes nothing.
	ErrInstanceStale = dao.ErrInstanceContentUpdateStale
	// ErrInstanceDefault is returned by [InstanceDelete] when the instance is the default of its project.
	ErrInstanceDefault = dao.ErrInstanceDeleteDefault
	// ErrInstancesFull is returned by [InstancesCreate] when the project would hold more instances than it
	// may.
	ErrInstancesFull = errors.New("instances full")
	// ErrInstanceLinksStale is returned by [InstanceLinksUpdate] when the links of the instance changed since
	// the caller read them. The write changes nothing.
	ErrInstanceLinksStale = dao.ErrInstanceLinksUpdateStale
	// ErrPluginVersionNotFound is returned when the registry holds no such version of the plugin.
	ErrPluginVersionNotFound = dao.ErrPluginVersionNotFound
	// ErrPluginModuleNotFound is returned when the registry holds no such version of the plugin, or the
	// version ships without the module.
	ErrPluginModuleNotFound = dao.ErrPluginModuleNotFound
	// ErrPluginMessagesNotFound is returned when the registry holds no such version of the plugin, or the
	// version is not translated in the language.
	ErrPluginMessagesNotFound = dao.ErrPluginMessagesNotFound
	// ErrPluginVersionExists is returned by [PluginVersionPublish] when the registry already holds the version.
	ErrPluginVersionExists = dao.ErrPluginVersionExists
	// ErrPluginMessagesStale is returned by [PluginMessagesUpdate] when a request token no newer than the one
	// of the last write of the version's translations signed the write. The write changes nothing.
	ErrPluginMessagesStale = errors.New("plugin messages written since the request was signed")
)

// ProjectOwnerDao checks that a user owns a project. A service that checks ownership without the project lock
// takes it for [checkProjectOwnership].
type ProjectOwnerDao interface {
	Exec(ctx context.Context, request *dao.ProjectOwnedRequest) (bool, error)
}

// projectOwnershipOpts names the project to check and the user who claims it.
type projectOwnershipOpts struct {
	projectID uuid.UUID
	ownerID   uuid.UUID
}

// checkProjectOwnership returns [ErrProjectNotFound] unless the user owns the project, so another
// user's project reads as missing.
func checkProjectOwnership(ctx context.Context, daoOwner ProjectOwnerDao, opts projectOwnershipOpts) error {
	ctx, span := otel.Tracer().Start(ctx, "core.checkProjectOwnership")
	defer span.End()

	owned, err := daoOwner.Exec(ctx, &dao.ProjectOwnedRequest{ID: opts.projectID, OwnerID: opts.ownerID})
	if err != nil {
		return otel.ReportError(span, err)
	}

	if !owned {
		return otel.ReportError(span, ErrProjectNotFound)
	}

	return nil
}

// ProjectLockDao locks a project its owner names until the transaction ends, and stamps its edit. Every
// service that writes a project's content takes it for [lockOwnedProject].
type ProjectLockDao interface {
	Exec(ctx context.Context, request *dao.ProjectLockRequest) (bool, error)
}

// lockOwnedProject locks the project for the rest of the transaction, so its writes run one at a time,
// stamps the edit as the project's EditedAt, and returns [ErrProjectNotFound] unless the user owns it. One
// query does all three, and a write that fails later rolls the stamp back with it.
//
// The stamp is the instant the write asks for the lock. The write stamps its own records once it holds the
// lock, so a write that waited still stamps them later than the write before it did.
//
// Every write to the project's content calls it before its first write, as TestProjectWriteLock checks.
func lockOwnedProject(ctx context.Context, daoLock ProjectLockDao, opts projectOwnershipOpts) error {
	ctx, span := otel.Tracer().Start(ctx, "core.lockOwnedProject")
	defer span.End()

	request := &dao.ProjectLockRequest{ID: opts.projectID, OwnerID: opts.ownerID, Now: time.Now()}

	owned, err := daoLock.Exec(ctx, request)
	if err != nil {
		return otel.ReportError(span, err)
	}

	if !owned {
		return otel.ReportError(span, ErrProjectNotFound)
	}

	return nil
}

// ProjectBytesDao reads how many bytes a project stores. Every service that grows a project takes it for
// [keepProjectBudget].
type ProjectBytesDao interface {
	Exec(ctx context.Context, request *dao.ProjectBytesRequest) (*dao.ProjectBytes, error)
}

// projectBudgetOpts names the project whose budget to keep.
type projectBudgetOpts struct {
	projectID uuid.UUID
}

// keepProjectBudget returns [ErrProjectBudget] when the project stores more than [ProjectBytesMax] bytes. A
// write runs it after its write, in the same transaction, so the count holds that write and a refusal
// rolls it back.
func keepProjectBudget(ctx context.Context, daoBytes ProjectBytesDao, opts projectBudgetOpts) error {
	ctx, span := otel.Tracer().Start(ctx, "core.keepProjectBudget")
	defer span.End()

	stored, err := daoBytes.Exec(ctx, &dao.ProjectBytesRequest{ID: opts.projectID})
	if err != nil {
		return otel.ReportError(span, err)
	}

	if stored.StoredBytes > ProjectBytesMax {
		return otel.ReportError(span, fmt.Errorf(
			"%w: %d bytes, over %d", ErrProjectBudget, stored.StoredBytes, ProjectBytesMax,
		))
	}

	return nil
}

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
