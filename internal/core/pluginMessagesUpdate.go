package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"

	"github.com/a-novel-kit/golib/otel"
	"github.com/a-novel-kit/golib/transaction"

	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

// PluginMessagesLockDao locks one version of a plugin until the transaction ends, and returns the last write of
// its translations.
type PluginMessagesLockDao interface {
	Exec(ctx context.Context, request *dao.PluginMessagesLockRequest) (*dao.PluginMessagesWrite, error)
}

// PluginMessagesUpdateDao stores translations of one version of a plugin, with the "iat" of the write.
type PluginMessagesUpdateDao interface {
	Exec(ctx context.Context, request *dao.PluginMessagesUpsertRequest) error
}

// PluginMessagesUpdateRequest holds translations of one version of a plugin.
type PluginMessagesUpdateRequest struct {
	// Plugin is the plugin's name, a DNS label (RFC 1035).
	Plugin string `validate:"required,dns_rfc1035_label"`
	// Version is the version the translations belong to, as a semantic version without build metadata.
	Version string `validate:"required,pluginversion"`

	// Languages holds the translations to store by language, a BCP 47 tag in its canonical spelling, as "fr-FR"
	// is: 1 to 100 languages, and not necessarily [PluginLanguageEnglish].
	Languages map[string]PluginTranslation `validate:"required,min=1,max=100,dive"`

	// IssuedAt is the "iat" of the request token an API key signed for the write, in whole seconds. Zero for a
	// request the route took without a token, as a local stack does. The route sets it, never the caller.
	IssuedAt time.Time
}

// PluginMessagesUpdate replaces translations of a published version of a plugin, all of them or none. Each
// language the request names is stored whole, in place of the one the version held, and the version keeps
// its other languages. A version the registry lacks returns [ErrPluginVersionNotFound].
//
// The version keeps the "iat" of the last write of its translations, its publication included. A write signed
// no later than that returns [ErrPluginMessagesStale] and changes nothing, so a request replayed, or signed
// before a newer one, never brings older translations back. The iat counts whole seconds: a key signs at most
// one write of a version's translations a second. A write no key signed, as a local stack takes, is not
// ordered, and leaves the version without an iat.
//
// The proof of a version covers its modules alone, so the write reads and stores no proof, and takes
// translations from any caller the route admits.
type PluginMessagesUpdate struct {
	daoLock    PluginMessagesLockDao
	dao        PluginMessagesUpdateDao
	transactor transaction.Transactor
}

func NewPluginMessagesUpdate(
	daoLock PluginMessagesLockDao, dao PluginMessagesUpdateDao, transactor transaction.Transactor,
) *PluginMessagesUpdate {
	return &PluginMessagesUpdate{daoLock: daoLock, dao: dao, transactor: transactor}
}

func (service *PluginMessagesUpdate) Exec(ctx context.Context, request *PluginMessagesUpdateRequest) error {
	ctx, span := otel.Tracer().Start(ctx, "core.PluginMessagesUpdate")
	defer span.End()

	span.SetAttributes(
		attribute.String("plugin.name", request.Plugin),
		attribute.String("plugin.version", request.Version),
	)

	err := checkPluginLanguages(request.Languages)
	if err != nil {
		return otel.ReportError(span, err)
	}

	err = validate.Struct(request)
	if err != nil {
		return otel.ReportError(span, errors.Join(err, ErrInvalidRequest))
	}

	err = checkPluginTranslations(request.Languages)
	if err != nil {
		return otel.ReportError(span, err)
	}

	key, err := parsePluginVersion(request.Version)
	if err != nil {
		return otel.ReportError(span, err)
	}

	key.Plugin = request.Plugin

	// The lock holds until the write commits, so of two writes of the version, the second reads the iat the
	// first stored.
	err = service.transactor.WithinTx(ctx, func(ctx context.Context) error {
		last, err := service.daoLock.Exec(ctx, &dao.PluginMessagesLockRequest{PluginVersionKey: key})
		if err != nil {
			return fmt.Errorf("lock version: %w", err)
		}

		if !request.IssuedAt.IsZero() && last.IssuedAt != nil && !request.IssuedAt.After(*last.IssuedAt) {
			return ErrPluginMessagesStale
		}

		err = service.dao.Exec(ctx, &dao.PluginMessagesUpsertRequest{
			PluginVersionKey: key,
			Languages:        sortPluginTranslations(request.Languages),
			IssuedAt:         lo.EmptyableToPtr(request.IssuedAt),
		})
		if err != nil {
			return fmt.Errorf("upsert messages: %w", err)
		}

		return nil
	})
	if err != nil {
		return otel.ReportError(span, fmt.Errorf("run transaction: %w", err))
	}

	return nil
}
