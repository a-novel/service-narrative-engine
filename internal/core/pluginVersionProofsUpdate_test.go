package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	servicejsonkeys "github.com/a-novel/service-json-keys/v2/pkg/go"
	"github.com/a-novel/service-json-keys/v2/pkg/go/servicejsonkeystest"

	"github.com/a-novel/service-narrative-engine/v2/internal/core"
	coremocks "github.com/a-novel/service-narrative-engine/v2/internal/core/mocks"
	"github.com/a-novel/service-narrative-engine/v2/internal/dao"
)

func TestPluginVersionProofsUpdate(t *testing.T) {
	t.Parallel()

	errFoo := errors.New("foo")

	const (
		// The ID of the API key that signed the request, and its proofs.
		apiKeyID = "publisher-key"

		// The proof the request carries for each of its two versions.
		composerProof = "header.composer.signature"
		timelineProof = "header.timeline.signature"

		// The checksums the registry stores for those versions. The timeline ships no migration.
		composerUI        = "composer ui checksum"
		composerMigration = "composer migration checksum"
		timelineUI        = "timeline ui checksum"
	)

	composer := dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Minor: 10}
	timeline := dao.PluginVersionKey{Plugin: "timeline", Major: 2, Prerelease: "dev.1"}

	composerItem := core.PluginVersionProofsUpdateItem{Plugin: "scenes-composer", Version: "1.10.0", Proof: composerProof}
	timelineItem := core.PluginVersionProofsUpdateItem{Plugin: "timeline", Version: "2.0.0-dev.1", Proof: timelineProof}

	// signedAgain returns a request the key of the request signed for these versions.
	signedAgain := func(proofs ...core.PluginVersionProofsUpdateItem) *core.PluginVersionProofsUpdateRequest {
		return &core.PluginVersionProofsUpdateRequest{Proofs: proofs, APIKeyID: apiKeyID}
	}

	composerChecksums := &dao.PluginVersionChecksums{
		PluginVersionKey: composer, UIChecksum: composerUI, MigrationChecksum: new(composerMigration),
		APIKeyID: new("leaked-key"), PublishedAt: createdAt,
	}
	timelineChecksums := &dao.PluginVersionChecksums{
		PluginVersionKey: timeline, UIChecksum: timelineUI, PublishedAt: createdAt,
	}

	// jsonKeysMock is what JSON Keys answers to a proof.
	type jsonKeysMock struct {
		// keyID is the ID of the API key that signed the proof.
		keyID string
		// claims are the claims JSON Keys decodes from the proof.
		claims map[string]any

		err error
	}

	// composerAnswer and timelineAnswer return the answer of JSON Keys to a proof that vouches for its version
	// as the registry stores it, changed by change.
	composerAnswer := func(change func(answer *jsonKeysMock)) *jsonKeysMock {
		answer := &jsonKeysMock{keyID: apiKeyID, claims: map[string]any{
			"plugin": "scenes-composer", "version": "1.10.0",
			"uiSHA256": composerUI, "migrationSHA256": composerMigration,
		}}
		change(answer)

		return answer
	}

	timelineAnswer := func(change func(answer *jsonKeysMock)) *jsonKeysMock {
		answer := &jsonKeysMock{keyID: apiKeyID, claims: map[string]any{
			"plugin": "timeline", "version": "2.0.0-dev.1", "uiSHA256": timelineUI,
		}}
		change(answer)

		return answer
	}

	vouches := func(*jsonKeysMock) {}

	withClaim := func(claim string, value any) func(answer *jsonKeysMock) {
		return func(answer *jsonKeysMock) { answer.claims[claim] = value }
	}

	// The read and the write a request for the composer then the timeline asks for.
	bothChecksums := &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{composer, timeline}}
	bothProofs := &dao.PluginVersionProofsUpdateRequest{
		APIKeyID: apiKeyID,
		Proofs: []dao.PluginVersionProofsUpdateItem{
			{PluginVersionKey: composer, Proof: composerProof},
			{PluginVersionKey: timeline, Proof: timelineProof},
		},
	}

	type testCase struct {
		name string

		request *core.PluginVersionProofsUpdateRequest

		// checksumsRequest is the read the service asks for. The DAO is not called when it is nil.
		checksumsRequest *dao.PluginVersionChecksumsSelectRequest
		checksumsMock    daoMock[[]*dao.PluginVersionChecksums]

		// jsonKeysMocks maps each proof JSON Keys verifies to its answer. JSON Keys verifies no other proof.
		jsonKeysMocks map[string]*jsonKeysMock

		// updateRequest is the write the service asks for. The DAO is not called when it is nil, so nothing is
		// stored.
		updateRequest *dao.PluginVersionProofsUpdateRequest
		updateMock    daoMock[[]*dao.PluginVersionKey]

		expectErr error
		// expectFault marks an error the request did not cause, which never reads as an invalid request. It
		// matches expectErr when a dependency failed.
		expectFault bool
		// expectRefused is the place of the list the service refuses, by its path in the body, and the rule it
		// breaks.
		expectRefused *core.FieldError
		// expectField is the field a refused request breaks, as the validator names it under the request, and
		// expectRule the rule it breaks.
		expectField string
		expectRule  string
	}

	// refusal returns a case for a request the service refuses at a place of its list, before it stores
	// anything.
	refusal := func(name, path, rule string, partial testCase) testCase {
		partial.name = "Error/" + name
		partial.expectErr, partial.expectRefused = core.ErrInvalidRequest, &core.FieldError{Path: path, Rule: rule}

		return partial
	}

	// invalid returns a case for a request the validator refuses, naming the field and the rule it breaks.
	invalid := func(name, field, rule string, request *core.PluginVersionProofsUpdateRequest) testCase {
		return testCase{
			name: "Error/" + name, request: request,
			expectErr: core.ErrInvalidRequest, expectField: field, expectRule: rule,
		}
	}

	// A request for count releases of the composer, 1.0.0 then 1.1.0 and so on, with what the service reads,
	// verifies and writes for it.
	many := func(count int) testCase {
		result := testCase{
			request:          signedAgain(),
			checksumsRequest: &dao.PluginVersionChecksumsSelectRequest{},
			jsonKeysMocks:    map[string]*jsonKeysMock{},
			updateRequest:    &dao.PluginVersionProofsUpdateRequest{APIKeyID: apiKeyID},
		}

		for i := range count {
			key := dao.PluginVersionKey{Plugin: "scenes-composer", Major: 1, Minor: i}
			version, proof, checksum := "1."+strconv.Itoa(i)+".0", "proof "+strconv.Itoa(i), "ui "+strconv.Itoa(i)

			result.request.Proofs = append(result.request.Proofs, core.PluginVersionProofsUpdateItem{
				Plugin: "scenes-composer", Version: version, Proof: proof,
			})
			result.checksumsRequest.Versions = append(result.checksumsRequest.Versions, key)
			result.checksumsMock.resp = append(result.checksumsMock.resp, &dao.PluginVersionChecksums{
				PluginVersionKey: key, UIChecksum: checksum, PublishedAt: createdAt,
			})
			result.jsonKeysMocks[proof] = &jsonKeysMock{keyID: apiKeyID, claims: map[string]any{
				"plugin": "scenes-composer", "version": version, "uiSHA256": checksum,
			}}
			result.updateRequest.Proofs = append(result.updateRequest.Proofs, dao.PluginVersionProofsUpdateItem{
				PluginVersionKey: key, Proof: proof,
			})
			result.updateMock.resp = append(result.updateMock.resp, &key)
		}

		return result
	}

	mostVersions := many(100)
	mostVersions.name = "Success/MostVersions"

	testCases := []testCase{
		{
			// The registry returns the versions in no particular order. Each proof is checked against the
			// checksums stored for its own version, and stored with the ID of the key of the request.
			name: "Success",

			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{timelineChecksums, composerChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(vouches), timelineProof: timelineAnswer(vouches),
			},

			updateRequest: bothProofs,
			updateMock:    daoMock[[]*dao.PluginVersionKey]{resp: []*dao.PluginVersionKey{&timeline, &composer}},
		},
		{
			name: "Success/OneVersion",

			request: signedAgain(timelineItem),

			checksumsRequest: &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{timeline}},
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{timelineProof: timelineAnswer(vouches)},

			updateRequest: &dao.PluginVersionProofsUpdateRequest{
				APIKeyID: apiKeyID,
				Proofs:   []dao.PluginVersionProofsUpdateItem{{PluginVersionKey: timeline, Proof: timelineProof}},
			},
			updateMock: daoMock[[]*dao.PluginVersionKey]{resp: []*dao.PluginVersionKey{&timeline}},
		},
		mostVersions,

		// A version named twice is refused at its second place, before the registry is read.
		refusal("Twice", "proofs[2]", "unique", testCase{
			request: signedAgain(composerItem, timelineItem, core.PluginVersionProofsUpdateItem{
				Plugin: "scenes-composer", Version: "1.10.0", Proof: "header.other.signature",
			}),
		}),
		// The versions before the one the registry lacks are checked first: the first place the service
		// refuses, in the order of the list, is the one reported.
		refusal("NotPublished", "proofs[1].version", "pluginpublished", testCase{
			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{composerProof: composerAnswer(vouches)},
		}),
		refusal("NotPublished/First", "proofs[0].version", "pluginpublished", testCase{
			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{timelineChecksums},
			},
		}),
		refusal("NotPublished/None", "proofs[0].version", "pluginpublished", testCase{
			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
		}),

		// PluginVersionPublish covers each way a proof fails to vouch for a version. These prove that the proof
		// of each place is checked against what the registry stores for its version, under its path in the
		// body.
		refusal("Proof/Refused", "proofs[1].proof", "pluginproof", testCase{
			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums, timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(vouches),
				timelineProof: {err: fmt.Errorf("%w: invalid signature", servicejsonkeys.ErrTokenRejected)},
			},
		}),
		// The second proof fails too, and is never verified.
		refusal("Proof/OtherKey", "proofs[0].proof", "pluginproof", testCase{
			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums, timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(func(answer *jsonKeysMock) { answer.keyID = "leaked-key" }),
			},
		}),
		// A proof signed for other modules than the stored ones cannot change what a version runs.
		refusal("Proof/OtherUIDigest", "proofs[0].proof", "pluginproof", testCase{
			request: signedAgain(composerItem),

			checksumsRequest: &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{composer}},
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(withClaim("uiSHA256", "another ui checksum")),
			},
		}),
		refusal("Proof/OtherMigrationDigest", "proofs[0].proof", "pluginproof", testCase{
			request: signedAgain(composerItem),

			checksumsRequest: &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{composer}},
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(withClaim("migrationSHA256", composerUI)),
			},
		}),
		// The stored version ships no migration, so its proof carries no digest of one.
		refusal("Proof/MigrationDigestWithoutMigration", "proofs[0].proof", "pluginproof", testCase{
			request: signedAgain(timelineItem),

			checksumsRequest: &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{timeline}},
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				timelineProof: timelineAnswer(withClaim("migrationSHA256", composerMigration)),
			},
		}),
		// The proof of one version of the request does not vouch for another.
		refusal("Proof/OtherVersion", "proofs[0].proof", "pluginproof", testCase{
			request: signedAgain(core.PluginVersionProofsUpdateItem{
				Plugin: "scenes-composer", Version: "1.10.0", Proof: timelineProof,
			}),

			checksumsRequest: &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{composer}},
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{timelineProof: timelineAnswer(vouches)},
		}),

		{
			// JSON Keys failing is no fault of the publisher.
			name: "Error/JSONKeysFailure",

			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums, timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{composerProof: {err: errFoo}},

			expectErr:   errFoo,
			expectFault: true,
		},
		{
			name: "Error/SelectChecksums",

			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock:    daoMock[[]*dao.PluginVersionChecksums]{err: errFoo},

			expectErr:   errFoo,
			expectFault: true,
		},
		{
			name: "Error/Update",

			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums, timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(vouches), timelineProof: timelineAnswer(vouches),
			},

			updateRequest: bothProofs,
			updateMock:    daoMock[[]*dao.PluginVersionKey]{err: errFoo},

			expectErr:   errFoo,
			expectFault: true,
		},
		{
			// Nothing deletes a version, so the statement updates every version the check found. One that
			// updates none wrote nothing, and is a fault.
			name: "Error/NotAllUpdated",

			request: signedAgain(composerItem, timelineItem),

			checksumsRequest: bothChecksums,
			checksumsMock: daoMock[[]*dao.PluginVersionChecksums]{
				resp: []*dao.PluginVersionChecksums{composerChecksums, timelineChecksums},
			},

			jsonKeysMocks: map[string]*jsonKeysMock{
				composerProof: composerAnswer(vouches), timelineProof: timelineAnswer(vouches),
			},

			updateRequest: bothProofs,

			expectFault: true,
		},

		invalid("Proofs/Missing", "Proofs", "required", signedAgain()),
		invalid("Proofs/None", "Proofs", "min", signedAgain([]core.PluginVersionProofsUpdateItem{}...)),
		invalid("Proofs/TooMany", "Proofs", "max", many(101).request),
		// The name and the version follow the rules of the registry's reads, which their own tests cover.
		invalid("Plugin", "Proofs[1].Plugin", "dns_rfc1035_label", signedAgain(
			composerItem, core.PluginVersionProofsUpdateItem{Plugin: "Time_Line", Version: "2.0.0-dev.1", Proof: timelineProof},
		)),
		invalid("Plugin/Missing", "Proofs[0].Plugin", "required", signedAgain(
			core.PluginVersionProofsUpdateItem{Version: "1.10.0", Proof: composerProof},
		)),
		invalid("Version", "Proofs[0].Version", "pluginversion", signedAgain(
			core.PluginVersionProofsUpdateItem{Plugin: "scenes-composer", Version: "1.10.0+build.5", Proof: composerProof},
		)),
		invalid("Version/Missing", "Proofs[0].Version", "required", signedAgain(
			core.PluginVersionProofsUpdateItem{Plugin: "scenes-composer", Proof: composerProof},
		)),
		invalid("Proof/Missing", "Proofs[0].Proof", "required", signedAgain(
			core.PluginVersionProofsUpdateItem{Plugin: "scenes-composer", Version: "1.10.0"},
		)),
		invalid("Proof/TooLong", "Proofs[0].Proof", "max", signedAgain(
			core.PluginVersionProofsUpdateItem{
				Plugin: "scenes-composer", Version: "1.10.0", Proof: strings.Repeat("a", pluginProofMax+1),
			},
		)),
		// The route always verifies a key: a request that names none is no request of the route.
		invalid("APIKeyID/Missing", "APIKeyID", "required", &core.PluginVersionProofsUpdateRequest{
			Proofs: []core.PluginVersionProofsUpdateItem{composerItem},
		}),
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			mockChecksums := coremocks.NewMockPluginVersionProofsUpdateDaoChecksums(t)

			if testCase.checksumsRequest != nil {
				mockChecksums.EXPECT().
					Exec(mock.Anything, testCase.checksumsRequest).
					Return(testCase.checksumsMock.resp, testCase.checksumsMock.err)
			}

			mockJSONKeys := coremocks.NewMockPluginProofServiceJSONKeys(t)

			for proof, answer := range testCase.jsonKeysMocks {
				mockJSONKeys.EXPECT().
					VerifyProof(mock.Anything, mock.MatchedBy(func(request *servicejsonkeys.VerifyProofRequest) bool {
						return request.Proof == proof
					})).
					RunAndReturn(func(
						_ context.Context, request *servicejsonkeys.VerifyProofRequest,
					) (*servicejsonkeys.APIKeyProof, error) {
						if answer.err != nil {
							return nil, answer.err
						}

						// JSON Keys decodes the claims of a proof into the value the service hands it.
						encoded, err := json.Marshal(answer.claims)
						if err != nil {
							panic(err)
						}

						err = json.Unmarshal(encoded, request.Claims)
						if err != nil {
							panic(err)
						}

						return &servicejsonkeys.APIKeyProof{KeyID: answer.keyID}, nil
					}).
					Once()
			}

			mockUpdate := coremocks.NewMockPluginVersionProofsUpdateDaoUpdate(t)

			if testCase.updateRequest != nil {
				mockUpdate.EXPECT().
					Exec(mock.Anything, testCase.updateRequest).
					Return(testCase.updateMock.resp, testCase.updateMock.err)
			}

			service := core.NewPluginVersionProofsUpdate(mockChecksums, mockUpdate, mockJSONKeys)

			err := service.Exec(t.Context(), testCase.request)

			if testCase.expectFault {
				require.Error(t, err)
				require.NotErrorIs(t, err, core.ErrInvalidRequest)
			}

			// A fault of the service itself matches no error of a dependency.
			if testCase.expectErr != nil || !testCase.expectFault {
				require.ErrorIs(t, err, testCase.expectErr)
			}

			if testCase.expectRefused != nil {
				refused, ok := errors.AsType[*core.FieldError](err)
				require.True(t, ok)
				require.Equal(t, testCase.expectRefused, refused)
			}

			if testCase.expectField == "" {
				return
			}

			fields, ok := errors.AsType[validator.ValidationErrors](err)
			require.True(t, ok)
			require.Len(t, fields, 1)
			require.Equal(t, "PluginVersionProofsUpdateRequest."+testCase.expectField, fields[0].Namespace())
			require.Equal(t, testCase.expectRule, fields[0].Tag())
		})
	}

	// The cases above stand in for JSON Keys. These run its own verifier on proofs a key signed, so the service
	// reads the claims as a publisher writes them.
	const purpose = servicejsonkeys.APIKeyPurposePublishNarrativeEnginePlugin

	publisher := servicejsonkeystest.NewAPIKey(t, purpose)
	// A key JSON Keys serves as leaked refuses what it signed: its owner signs its versions again with another.
	leaked := servicejsonkeystest.NewAPIKey(t, purpose)
	leaked.Leaked = true

	verifier, err := servicejsonkeys.NewAPIKeyVerifier(servicejsonkeystest.APIKeys{publisher, leaked}, purpose)
	require.NoError(t, err)

	signedCases := []struct {
		name string

		// key signs the proof of a request the publisher's key authenticated.
		key *servicejsonkeystest.APIKey

		// expectRefused is the place the refusal names, and the rule it breaks. Nil for a proof the registry
		// takes.
		expectRefused *core.FieldError
	}{
		{name: "Success/Signed", key: publisher},
		{
			name: "Error/Proof/SignedByLeakedKey", key: leaked,
			expectRefused: &core.FieldError{Path: "proofs[0].proof", Rule: "pluginproof"},
		},
	}

	for _, testCase := range signedCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			token := testCase.key.Sign(t, servicejsonkeystest.TypProof, testCase.key.ProofClaims(map[string]any{
				"plugin": "scenes-composer", "version": "1.10.0",
				"uiSHA256": composerUI, "migrationSHA256": composerMigration,
			}))

			mockChecksums := coremocks.NewMockPluginVersionProofsUpdateDaoChecksums(t)
			mockChecksums.EXPECT().
				Exec(mock.Anything, &dao.PluginVersionChecksumsSelectRequest{Versions: []dao.PluginVersionKey{composer}}).
				Return([]*dao.PluginVersionChecksums{composerChecksums}, nil)

			mockUpdate := coremocks.NewMockPluginVersionProofsUpdateDaoUpdate(t)

			if testCase.expectRefused == nil {
				mockUpdate.EXPECT().
					Exec(mock.Anything, &dao.PluginVersionProofsUpdateRequest{
						APIKeyID: publisher.ID,
						Proofs:   []dao.PluginVersionProofsUpdateItem{{PluginVersionKey: composer, Proof: token}},
					}).
					Return([]*dao.PluginVersionKey{&composer}, nil)
			}

			request := &core.PluginVersionProofsUpdateRequest{
				Proofs: []core.PluginVersionProofsUpdateItem{
					{Plugin: "scenes-composer", Version: "1.10.0", Proof: token},
				},
				APIKeyID: publisher.ID,
			}

			err := core.NewPluginVersionProofsUpdate(mockChecksums, mockUpdate, verifier).Exec(t.Context(), request)
			if testCase.expectRefused == nil {
				require.NoError(t, err)

				return
			}

			refused, ok := errors.AsType[*core.FieldError](err)
			require.True(t, ok)
			require.Equal(t, testCase.expectRefused, refused)
		})
	}
}
