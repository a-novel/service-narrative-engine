package core

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"

	"github.com/a-novel-kit/golib/otel"

	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

// PluginMessagesUpdateDao stores translations of one version of a plugin.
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
	Languages map[string]PluginTranslation `validate:"required,min=1,max=100,dive,keys,pluginlanguage,endkeys"`
}

// PluginMessagesUpdate replaces translations of a published version of a plugin, all of them or none. Each
// language the request names is stored whole, in place of the one the version held, and the version keeps
// its other languages. A version the registry lacks returns [ErrPluginVersionNotFound].
//
// The proof of a version covers its modules alone, so the write reads and stores no proof, and takes
// translations from any caller the route admits.
type PluginMessagesUpdate struct {
	dao PluginMessagesUpdateDao
}

func NewPluginMessagesUpdate(dao PluginMessagesUpdateDao) *PluginMessagesUpdate {
	return &PluginMessagesUpdate{dao: dao}
}

func (service *PluginMessagesUpdate) Exec(ctx context.Context, request *PluginMessagesUpdateRequest) error {
	ctx, span := otel.Tracer().Start(ctx, "core.PluginMessagesUpdate")
	defer span.End()

	span.SetAttributes(
		attribute.String("plugin.name", request.Plugin),
		attribute.String("plugin.version", request.Version),
	)

	err := validate.Struct(request)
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

	err = service.dao.Exec(ctx, &dao.PluginMessagesUpsertRequest{
		PluginVersionKey: key,
		Languages:        sortPluginTranslations(request.Languages),
	})
	if err != nil {
		return otel.ReportError(span, fmt.Errorf("upsert messages: %w", err))
	}

	return nil
}
