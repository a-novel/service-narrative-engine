import pluginExportsCases from "../../../../../internal/core/testdata/plugin.exports.cases.json";
import pluginLinksCases from "../../../../../internal/core/testdata/plugin.links.cases.json";
import { accessToken, api, authApi } from "./fixtures";

import { createHash, randomUUID } from "node:crypto";

import { beforeAll, describe, expect, it } from "vitest";

import { expectStatus } from "@a-novel-kit/nodelib-test/http";
import { anonymousAccessToken } from "@a-novel/service-authentication-rest-test";
import {
  PluginExportsSchema,
  type PluginLinks,
  PluginLinksSchema,
  type PluginManifest,
  type PluginMessages,
  PluginMessagesSchema,
  PluginMessagesUpdateRequestSchema,
  type PluginVersionChecksums,
  PluginVersionPublishLanguageSchema,
  type PluginVersionPublishRequest,
  PluginVersionPublishRequestSchema,
  pluginList,
  pluginManifestGet,
  pluginMessagesGet,
  pluginMessagesUpdate,
  pluginMigrationGet,
  pluginUIGet,
  pluginVersionChecksumsList,
  pluginVersionList,
  pluginVersionProofsUpdate,
  pluginVersionPublish,
} from "@a-novel/service-narrative-engine-rest";

// A version the registry lacks, for what the read routes answer without one.
const absent = { plugin: "absent-plugin", version: "1.0.0" };

// The registry never removes a version, so each run publishes plugins of its own. The test stack runs without
// service tokens, so its registry takes a publication without a request token, and JSON Keys holds no API key
// to sign one with.
const run = randomUUID().slice(0, 8);
const plugin = `test-${run}`;
// A plugin that only has a prerelease, which no list returns.
const unreleased = `test-${run}-dev`;

const english = {
  title: "Test plugin",
  description: "A plugin the tests publish.",
  messages: { exports: { items: "Items" } },
};
const french = {
  title: "Greffon de test",
  description: "Un greffon que les tests publient.",
  messages: { exports: { items: "Éléments" } },
};

const migration = "export default (content) => ({ migrated: content });";

// A rule over the items every version exports.
const links: PluginLinks = {
  order: {
    rule: "sequence",
    steps: { select: "$.items[*]", id: "/id", target: "items" },
    parts: { select: "$.parts[*]", id: "/id" },
  },
};

/** Returns a version of the run's plugin that the registry takes, with the members of `change` in place of its own. */
function versionOf(version: string, change: Partial<PluginVersionPublishRequest> = {}): PluginVersionPublishRequest {
  return {
    plugin,
    version,
    schema: { type: "object", default: { items: [] }, properties: { items: { type: "array" } } },
    exports: { items: { name: "exports.items", select: "$.items[*]", id: "/id", label: "/title" } },
    ui: `export default ${JSON.stringify(`ui ${version}`)};`,
    languages: { en: english },
    ...change,
  };
}

/** Publishes a version as its publisher does: as the JSON it would sign. */
async function publish(version: unknown): Promise<void> {
  await pluginVersionPublish(api, undefined, JSON.stringify(version));
}

/** Returns the checksum the registry gives a module: the SHA-256 of its bytes, in lowercase hex. */
function checksumOf(source: string): string {
  return createHash("sha256").update(source).digest("hex");
}

const first = versionOf("1.0.0");
const second = versionOf("1.1.0", { migration, languages: { en: english, fr: french } });
const prerelease = versionOf("2.0.0-dev.1");

// The versions every test reads, in the order the suite publishes them.
const published = [first, second, prerelease, versionOf("0.1.0-dev.1", { plugin: unreleased })];

beforeAll(async () => {
  for (const version of published) {
    await publish(version);
  }
});

describe("pluginVersionPublish", () => {
  it("publishes a version whole", async () => {
    const version = versionOf("1.0.0", { plugin: `${plugin}-whole`, migration });
    await expect(publish(version)).resolves.toBeUndefined();

    await expect(pluginManifestGet(api, accessToken, version)).resolves.toMatchObject({
      plugin: version.plugin,
      version: "1.0.0",
      schema: version.schema,
      exports: version.exports,
      hasMigration: true,
    });
  });

  it("serves the rules of a version as they were published", async () => {
    const version = versionOf("1.0.0", { plugin: `${plugin}-links`, links });
    await publish(version);

    const manifest = await pluginManifestGet(api, accessToken, version);
    expect(manifest.links).toEqual(links);
  });

  it("serves every name of a document as it was published, __proto__ included", async () => {
    const names = '{"a":"A","__proto__":"B","constructor":"C"}';
    const version = versionOf("1.0.0", {
      plugin: `${plugin}-names`,
      schema: JSON.parse(names),
      links: JSON.parse(`{"order":${JSON.stringify(links.order)},"__proto__":${JSON.stringify(links.order)}}`),
      languages: { en: { ...english, messages: JSON.parse(names) } },
    });
    await publish(version);

    const query = new URLSearchParams({ plugin: version.plugin, version: version.version }).toString();
    // Without a schema, the client returns the body as the server wrote it.
    const wireManifest = await api.fetch<PluginManifest>(`/v1/plugin/version?${query}`, undefined, { accessToken });
    const wireMessages = await api.fetch<PluginMessages>(
      `/v1/plugin/version/messages?${query}&language=en`,
      undefined,
      { accessToken }
    );

    const manifest = await pluginManifestGet(api, accessToken, version);
    const { messages } = await pluginMessagesGet(api, accessToken, { ...version, language: "en" });

    for (const [document, wire] of [
      [manifest.links, wireManifest.links],
      [manifest.schema, wireManifest.schema],
      [messages, wireMessages.messages],
    ]) {
      // An equality matcher reads the prototype of an object in place of its own member of that name.
      expect(Object.hasOwn(document!, "__proto__")).toBe(true);
      expect(JSON.stringify(document)).toBe(JSON.stringify(wire));
    }
  });

  it("serves no rule for a version published without any", async () => {
    const manifest = await pluginManifestGet(api, accessToken, first);
    expect(manifest.links).toEqual({});
  });

  it("stores neither a proof nor the ID of a key for a version published without a request token", async () => {
    const manifest = await pluginManifestGet(api, accessToken, first);
    expect(manifest.proof).toBeUndefined();
    expect(manifest.apiKeyID).toBeUndefined();
  });

  it("returns 409 for a version the registry holds, and leaves it as it is", async () => {
    await expectStatus(publish({ ...first, ui: "export default 'another module';" }), 409);

    const module = await pluginUIGet(api, accessToken, first);
    await expect(module.text()).resolves.toBe(first.ui);
  });

  it.each([
    ["a schema that uses a format", { schema: { type: "string", format: "date" } }, { schema: "pluginschema" }],
    [
      "a schema that references another document",
      { schema: { properties: { beat: { $ref: "https://example.com/beat.json" } } } },
      { schema: "pluginschema" },
    ],
    [
      "a schema that references what is no subschema",
      { schema: { properties: { beat: { $ref: "#/default" } }, default: { type: "string" } } },
      { schema: "pluginschema" },
    ],
    [
      "an export whose path leaves the subset",
      { exports: { items: { name: "exports.items", select: "$..items[*]", id: "/id", label: "/title" } } },
      { exports: "pluginexports" },
    ],
    [
      "a rule of an unknown kind",
      { links: { order: { ...links.order, rule: "graph" } } },
      { "links[order].rule": "pluginlinks" },
    ],
    [
      "a rule whose path leaves the subset",
      { links: { order: { ...links.order, parts: { select: "$..parts[*]", id: "/id" } } } },
      { "links[order].parts.select": "pluginlinks" },
    ],
    [
      "a rule that takes the name of an export for other items",
      { links: { order: { ...links.order, steps: { select: "$.others[*]", id: "/id", target: "items" } } } },
      { "links[order].steps.select": "pluginlinks" },
    ],
    [
      "a rule whose relationship reads as a path",
      { links: { "acts.order": { ...links.order, rule: "graph" } } },
      { 'links["acts.order"].rule': "pluginlinks" },
    ],
    ["a version without English", { languages: { fr: french } }, { languages: "pluginenglish" }],
    [
      "a language in another spelling than its tag",
      { languages: { en: english, fr_fr: french } },
      { "languages[fr_fr]": "pluginlanguage" },
    ],
    [
      "a language that is none",
      { languages: JSON.parse(`{"en":${JSON.stringify(english)},"__proto__":${JSON.stringify(french)}}`) },
      { "languages[__proto__]": "pluginlanguage" },
    ],
    [
      "an English without a title",
      { languages: { en: { ...english, title: "" } } },
      { "languages[en].title": "required" },
    ],
    ["an empty UI module", { ui: "" }, { ui: "min" }],
    ["a version with build metadata", { version: "3.0.0+build.5" }, { version: "pluginversion" }],
    ["a name that is no DNS label", { plugin: "Test Plugin" }, { plugin: "dns_rfc1035_label" }],
    // No key vouches for a proof sent without a request token.
    ["a proof sent without a request token", { proof: "header.claims.signature" }, { proof: "pluginproof" }],
  ])("returns 422 naming the field for %s, and stores nothing", async (_, change, invalidFields) => {
    const refused = { ...versionOf("3.0.0"), ...change };

    await expect(publish(refused)).rejects.toMatchObject({ status: 422, tags: { invalidFields } });
    await expectStatus(pluginManifestGet(api, accessToken, { plugin, version: "3.0.0" }), 404);
  });

  it("returns 422 naming the document that repeats a name, and stores nothing", async () => {
    // No JavaScript object repeats a name, so this body is written by hand: an escape spells "rule" a second time.
    const body = JSON.stringify(versionOf("3.0.0", { links })).replace(
      `"rule":"sequence"`,
      `"rule":"sequence","\\u0072ule":"sequence"`
    );

    await expect(pluginVersionPublish(api, undefined, body)).rejects.toMatchObject({
      status: 422,
      tags: { invalidFields: { links: "uniquenames" } },
    });
    await expectStatus(pluginManifestGet(api, accessToken, { plugin, version: "3.0.0" }), 404);
  });

  it("returns 400 for a body that is no JSON", async () => {
    await expectStatus(pluginVersionPublish(api, undefined, `{"plugin": "${plugin}",`), 400);
  });

  it("returns 400 for a member the registry does not know, and stores nothing", async () => {
    // The member a manifest reserves, which the registry does not store.
    const withReserved = { ...versionOf("4.0.0"), aiSchema: { type: "object" } };

    await expectStatus(publish(withReserved), 400);
    await expectStatus(pluginManifestGet(api, accessToken, { plugin, version: "4.0.0" }), 404);
  });

  it.each([
    ["in another case", `"Links": {}`],
    ["a second time", `"links": {}`],
    ["a second time, escaped", `"l\\u0069nks": {}`],
  ])("returns 400 for a member sent %s, and stores nothing", async (_, second) => {
    const body = JSON.stringify(versionOf("5.0.0", { links })).replace(/}$/, `, ${second}}`);

    await expectStatus(pluginVersionPublish(api, undefined, body), 400);
    await expectStatus(pluginManifestGet(api, accessToken, { plugin, version: "5.0.0" }), 404);
  });
});

describe("pluginMessagesUpdate", () => {
  // A version of its own, so the translations the other tests read stay as published.
  const translated = versionOf("1.0.0", { plugin: `${plugin}-messages` });

  /** Replaces translations of that version as their publisher does: as the JSON it would sign. */
  async function update(body: Record<string, unknown>): Promise<void> {
    await pluginMessagesUpdate(
      api,
      undefined,
      JSON.stringify({ plugin: translated.plugin, version: "1.0.0", ...body })
    );
  }

  beforeAll(async () => {
    await publish(translated);
  });

  it("replaces a language, which reads back as sent", async () => {
    const renamed = { ...english, title: "Test plugin, renamed", messages: { exports: { items: "Entries" } } };
    await expect(update({ languages: { en: renamed } })).resolves.toBeUndefined();

    await expect(pluginMessagesGet(api, accessToken, { ...translated, language: "en" })).resolves.toEqual({
      language: "en",
      ...renamed,
    });
  });

  it("adds a language, and keeps the ones the body leaves out", async () => {
    await expect(update({ languages: { fr: french } })).resolves.toBeUndefined();

    await expect(pluginMessagesGet(api, accessToken, { ...translated, language: "fr" })).resolves.toEqual({
      language: "fr",
      ...french,
    });
    await expect(pluginMessagesGet(api, accessToken, { ...translated, language: "en" })).resolves.toMatchObject({
      language: "en",
    });
  });

  it("leaves the manifest of the version as it was published", async () => {
    const before = await pluginManifestGet(api, accessToken, translated);
    await update({ languages: { es: { ...english, title: "Complemento de prueba" } } });

    await expect(pluginManifestGet(api, accessToken, translated)).resolves.toEqual(before);
  });

  it("returns 404 for an absent version", async () => {
    await expectStatus(update({ ...absent, languages: { en: english } }), 404);
  });

  it("returns 422 naming the field for a language without a title, and stores nothing", async () => {
    const refused = update({ languages: { de: { ...english, title: "" }, it: english } });

    await expect(refused).rejects.toMatchObject({
      status: 422,
      tags: { invalidFields: { "languages[de].title": "required" } },
    });
    await expectStatus(pluginMessagesGet(api, accessToken, { ...translated, language: "it" }), 404);
  });

  it("returns 422 for a body that names no language", async () => {
    await expect(update({ languages: {} })).rejects.toMatchObject({
      status: 422,
      tags: { invalidFields: { languages: "min" } },
    });
  });

  it("returns 400 for a member the registry does not know, and stores nothing", async () => {
    // A proof belongs to the modules of a version, which this route does not write.
    await expectStatus(update({ languages: { pt: english }, proof: "header.claims.signature" }), 400);
    await expectStatus(pluginMessagesGet(api, accessToken, { ...translated, language: "pt" }), 404);
  });
});

describe("pluginVersionProofsUpdate", () => {
  it("returns 401 without a request token, on a stack that takes every other request without one", async () => {
    const body = { proofs: [{ plugin, version: "1.0.0", proof: "header.claims.signature" }] };

    await expectStatus(pluginVersionProofsUpdate(api, undefined, JSON.stringify(body)), 401);
  });
});

// The server's tests run the same cases, so both validators agree on each of them.
describe("PluginExportsSchema", () => {
  it("has cases to check", () => {
    expect(pluginExportsCases.length).toBeGreaterThan(0);
  });

  for (const testCase of pluginExportsCases) {
    it(`agrees with the server on ${testCase.name}`, () => {
      expect(PluginExportsSchema.safeParse(testCase.document).success).toBe(testCase.valid);
    });
  }
});

describe("PluginLinksSchema", () => {
  it("has cases to check", () => {
    expect(pluginLinksCases.length).toBeGreaterThan(0);
  });

  for (const testCase of pluginLinksCases) {
    it(`agrees with the server on ${testCase.name}`, () => {
      expect(PluginLinksSchema.safeParse(testCase.document).success).toBe(testCase.refused === undefined);
    });
  }
});

// The server refuses the same languages with `notblank`, and its own tests hold those cases.
describe("PluginVersionPublishRequestSchema", () => {
  const names = '{"a":"A","__proto__":"B","constructor":"C"}';

  it("keeps every name of a document, __proto__ included", () => {
    const rules = `{"__proto__":${JSON.stringify(links.order)}}`;
    const version = versionOf("1.0.0", {
      schema: JSON.parse(names),
      links: JSON.parse(rules),
      languages: { en: { ...english, messages: JSON.parse(names) } },
    });

    const parsed = PluginVersionPublishRequestSchema.parse(version);
    expect(JSON.stringify(parsed.schema)).toBe(names);
    expect(JSON.stringify(parsed.links)).toBe(rules);
    expect(JSON.stringify(parsed.languages.en?.messages)).toBe(names);
  });

  it("names the place of a refused rule", () => {
    const version = versionOf("1.0.0", {
      links: JSON.parse(`{"__proto__":{"rule":"graph","steps":${JSON.stringify(links.order?.steps)}}}`),
    });

    const { error } = PluginVersionPublishRequestSchema.safeParse(version);
    expect(error?.issues.map((issue) => issue.path)).toEqual([["links", "__proto__", "rule"]]);
  });

  it("names the place of an export whose name is refused", () => {
    const version = versionOf("1.0.0", { exports: JSON.parse(`{"__proto__":${JSON.stringify(first.exports.items)}}`) });

    const { error } = PluginVersionPublishRequestSchema.safeParse(version);
    expect(error?.issues.map((issue) => issue.path)).toEqual([["exports", "__proto__"]]);
  });

  it("keeps the name of every language, for the server to refuse the ones that are none", () => {
    const languages = `{"en":${JSON.stringify(english)},"__proto__":${JSON.stringify(french)}}`;
    const version = versionOf("1.0.0", { languages: JSON.parse(languages) });

    expect(JSON.stringify(PluginVersionPublishRequestSchema.parse(version).languages)).toBe(languages);
  });

  for (const document of [undefined, null, [], "a", 1]) {
    it(`refuses ${JSON.stringify(document)} in place of a document`, () => {
      const version = { ...versionOf("1.0.0"), schema: document };
      expect(PluginVersionPublishRequestSchema.safeParse(version).success).toBe(false);
    });
  }
});

describe("PluginMessagesUpdateRequestSchema", () => {
  it("keeps the name of every language, for the server to refuse the ones that are none", () => {
    const languages = `{"__proto__":${JSON.stringify(french)}}`;
    const request = { plugin, version: "1.0.0", languages: JSON.parse(languages) };

    expect(JSON.stringify(PluginMessagesUpdateRequestSchema.parse(request).languages)).toBe(languages);
  });
});

describe("the schemas that hold a record", () => {
  const names = JSON.parse('{"a":"A","__proto__":"B","constructor":"C"}');
  const languages = { en: { ...english, messages: names } };

  // What a record of each kind exports: names that are any text, and the schema of a value.
  const text = { type: "string" };
  const documentOf = { type: "object", propertyNames: text, additionalProperties: {} };
  const languagesOf = {
    type: "object",
    propertyNames: text,
    additionalProperties: {
      type: "object",
      properties: { messages: documentOf },
      required: ["title", "description", "messages"],
      additionalProperties: false,
    },
  };

  const cases = [
    {
      name: "PluginMessagesSchema",
      schema: PluginMessagesSchema,
      value: { language: "en", ...english, messages: names },
      properties: { messages: documentOf },
    },
    {
      name: "PluginVersionPublishRequestSchema",
      schema: PluginVersionPublishRequestSchema,
      value: versionOf("1.0.0", {
        schema: names,
        links: JSON.parse(`{"__proto__":${JSON.stringify(links.order)}}`),
        languages,
      }),
      properties: {
        schema: documentOf,
        exports: {
          type: "object",
          propertyNames: { type: "string", pattern: "^[A-Za-z][A-Za-z0-9_-]*$" },
          additionalProperties: {
            type: "object",
            required: ["name", "select", "id", "label"],
            additionalProperties: false,
          },
        },
        links: {
          type: "object",
          propertyNames: text,
          additionalProperties: { type: "object", required: ["rule", "steps"], additionalProperties: false },
        },
        languages: languagesOf,
      },
    },
    {
      name: "PluginMessagesUpdateRequestSchema",
      schema: PluginMessagesUpdateRequestSchema,
      value: { plugin, version: "1.0.0", languages },
      properties: { languages: languagesOf },
    },
  ];

  for (const { name, schema, value, properties } of cases) {
    it(`encodes what ${name} decodes, every name included`, () => {
      const decoded = schema.parse(value);
      expect(JSON.stringify(decoded)).toContain('"__proto__"');
      expect(JSON.stringify(schema.encode(decoded as never))).toBe(JSON.stringify(decoded));
    });

    it(`exports ${name} as a JSON Schema`, () => {
      expect(schema.toJSONSchema()).toMatchObject({ type: "object", properties });
    });
  }

  for (const { name, schema, value } of cases.filter(({ properties }) => "languages" in properties)) {
    for (const languages of [undefined, null, "en", []]) {
      it(`refuses ${JSON.stringify(languages)} in place of the languages of ${name}`, () => {
        const { error } = schema.safeParse({ ...value, languages });
        expect(error?.issues).toMatchObject([{ code: "invalid_type", expected: "record", path: ["languages"] }]);
      });
    }
  }
});

describe("PluginVersionPublishLanguageSchema", () => {
  it("refuses a blank title and a blank description", () => {
    expect(PluginVersionPublishLanguageSchema.safeParse(english).success).toBe(true);
    expect(PluginVersionPublishLanguageSchema.safeParse({ ...english, title: "   " }).success).toBe(false);
    expect(PluginVersionPublishLanguageSchema.safeParse({ ...english, description: " \t" }).success).toBe(false);
  });
});

describe("pluginList", () => {
  it("returns a page of plugins with their total", async () => {
    const page = await pluginList(api, accessToken);
    expect(page.plugins.length).toBeGreaterThan(0);
    expect(page.total).toBeGreaterThanOrEqual(page.plugins.length);
  });

  it("lists a published plugin with its latest release, in English", async () => {
    const { plugins } = await pluginList(api, accessToken, { limit: 500 });
    expect(plugins).toContainEqual({ name: plugin, version: "1.1.0", ...english, messages: undefined });
  });

  it("reads a plugin in a language its latest release is translated in", async () => {
    const { plugins } = await pluginList(api, accessToken, { language: "fr", limit: 500 });
    expect(plugins).toContainEqual({ name: plugin, version: "1.1.0", ...french, messages: undefined });
  });

  it("leaves out a plugin that only has a prerelease", async () => {
    const { plugins } = await pluginList(api, accessToken, { limit: 500 });
    expect(plugins.map(({ name }) => name)).not.toContain(unreleased);
  });

  it("reads in English a language no plugin is translated in", async () => {
    await expect(pluginList(api, accessToken, { language: "de" })).resolves.toEqual(await pluginList(api, accessToken));
  });

  it("returns an empty page past the end", async () => {
    await expect(pluginList(api, accessToken, { limit: 500, offset: 1000000 })).resolves.toEqual({
      plugins: [],
      total: 0,
    });
  });

  it("returns 422 for a language that is no BCP 47 tag", async () => {
    await expectStatus(pluginList(api, accessToken, { language: "french!" }), 422);
  });

  it("returns 422 for a page over 500 plugins", async () => {
    await expectStatus(pluginList(api, accessToken, { limit: 501 }), 422);
  });

  it("returns 403 for an anonymous session", async () => {
    await expectStatus(pluginList(api, await anonymousAccessToken(authApi)), 403);
  });
});

describe("pluginManifestGet", () => {
  it("returns the manifest of a published version", async () => {
    const before = Date.now();
    const manifest = await pluginManifestGet(api, accessToken, second);

    expect(manifest).toMatchObject({
      plugin,
      version: "1.1.0",
      schema: second.schema,
      exports: second.exports,
      hasMigration: true,
      uiChecksum: checksumOf(second.ui),
    });
    expect(manifest.publishedAt.getTime()).toBeLessThanOrEqual(before);
  });

  it("gives two versions with the same schema the same schema checksum", async () => {
    const [older, newer] = await Promise.all([first, second].map((v) => pluginManifestGet(api, accessToken, v)));
    expect(older.hasMigration).toBe(false);
    expect(older.schemaChecksum).toBe(newer.schemaChecksum);
  });

  it("returns a prerelease by its exact name", async () => {
    await expect(pluginManifestGet(api, accessToken, prerelease)).resolves.toMatchObject({ version: "2.0.0-dev.1" });
  });

  it("returns 404 for an absent version", async () => {
    await expectStatus(pluginManifestGet(api, accessToken, absent), 404);
  });

  it("returns 422 for a version that is no semantic version", async () => {
    await expectStatus(pluginManifestGet(api, accessToken, { ...absent, version: "1.0" }), 422);
    await expectStatus(pluginManifestGet(api, accessToken, { ...absent, version: "1.0.0+build" }), 422);
  });

  it("returns 422 for a name that is no DNS label", async () => {
    await expectStatus(pluginManifestGet(api, accessToken, { ...absent, plugin: "Absent Plugin" }), 422);
    await expectStatus(pluginManifestGet(api, accessToken, { ...absent, plugin: "absent-" }), 422);
  });

  it("returns 403 for an anonymous session", async () => {
    await expectStatus(pluginManifestGet(api, await anonymousAccessToken(authApi), absent), 403);
  });
});

describe("pluginUIGet", () => {
  it("returns the UI module of a published version as JavaScript", async () => {
    const module = await pluginUIGet(api, accessToken, second);
    expect(module.type).toBe("text/javascript;charset=utf-8");
    await expect(module.text()).resolves.toBe(second.ui);
  });

  it("returns 404 for an absent version", async () => {
    await expectStatus(pluginUIGet(api, accessToken, absent), 404);
  });

  it("returns 422 for a version that is no semantic version", async () => {
    await expectStatus(pluginUIGet(api, accessToken, { ...absent, version: "latest" }), 422);
  });
});

describe("pluginMigrationGet", () => {
  it("returns the migration module of a published version", async () => {
    const module = await pluginMigrationGet(api, accessToken, second);
    await expect(module.text()).resolves.toBe(migration);
  });

  it("returns 404 for a version published without a migration", async () => {
    await expectStatus(pluginMigrationGet(api, accessToken, first), 404);
  });

  it("returns 404 for an absent version", async () => {
    await expectStatus(pluginMigrationGet(api, accessToken, absent), 404);
  });

  it("returns 422 for a version that is no semantic version", async () => {
    await expectStatus(pluginMigrationGet(api, accessToken, { ...absent, version: "latest" }), 422);
  });
});

describe("pluginMessagesGet", () => {
  it("returns the translations of a published version in each of its languages", async () => {
    await expect(pluginMessagesGet(api, accessToken, { ...second, language: "en" })).resolves.toEqual({
      language: "en",
      ...english,
    });
    await expect(pluginMessagesGet(api, accessToken, { ...second, language: "fr" })).resolves.toEqual({
      language: "fr",
      ...french,
    });
  });

  it("returns 404 for a language the version is not translated in", async () => {
    await expectStatus(pluginMessagesGet(api, accessToken, { ...first, language: "fr" }), 404);
  });

  it("returns 404 for an absent version", async () => {
    await expectStatus(pluginMessagesGet(api, accessToken, { ...absent, language: "en" }), 404);
  });

  it("returns 422 for a language that is no BCP 47 tag", async () => {
    await expectStatus(pluginMessagesGet(api, accessToken, { ...absent, language: "french!" }), 422);
  });
});

describe("pluginVersionList", () => {
  it("returns the releases published after a version, oldest first, without the prereleases", async () => {
    const { schemaChecksum } = await pluginManifestGet(api, accessToken, second);

    await expect(pluginVersionList(api, accessToken, { plugin, after: "0.0.0" })).resolves.toEqual({
      versions: [
        { version: "1.0.0", hasMigration: false, schemaChecksum },
        { version: "1.1.0", hasMigration: true, schemaChecksum },
      ],
      total: 2,
    });
    await expect(pluginVersionList(api, accessToken, { plugin, after: "1.0.0" })).resolves.toEqual({
      versions: [{ version: "1.1.0", hasMigration: true, schemaChecksum }],
      total: 1,
    });
  });

  it("returns an empty page for a plugin the registry lacks", async () => {
    await expect(pluginVersionList(api, accessToken, { plugin: absent.plugin, after: "1.0.0" })).resolves.toEqual({
      versions: [],
      total: 0,
    });
  });

  it("takes a prerelease to start after", async () => {
    await expect(
      pluginVersionList(api, accessToken, { plugin: absent.plugin, after: "1.0.0-dev.1", limit: 500, offset: 5 })
    ).resolves.toEqual({ versions: [], total: 0 });
  });

  it("returns 422 for a version that is no semantic version", async () => {
    await expectStatus(pluginVersionList(api, accessToken, { plugin: absent.plugin, after: "1.0" }), 422);
  });

  it("returns 422 for a page over 500 releases", async () => {
    await expectStatus(pluginVersionList(api, accessToken, { plugin: absent.plugin, after: "1.0.0", limit: 501 }), 422);
  });
});

describe("pluginVersionChecksumsList", () => {
  /** Reads the list from `offset` to its end, in pages of `limit` versions. */
  async function listFrom(offset: number, limit: number): Promise<PluginVersionChecksums[]> {
    const versions: PluginVersionChecksums[] = [];

    for (;;) {
      const page = await pluginVersionChecksumsList(api, undefined, { limit, offset: offset + versions.length });
      versions.push(...page.versions);

      if (page.versions.length === 0 || offset + versions.length >= page.total) return versions;
    }
  }

  /** Names a version as the registry keys it. */
  const key = ({ plugin, version }: { plugin: string; version: string }) => `${plugin}@${version}`;

  // Other tests publish into the same registry, so each test reads the whole list and keeps the versions the
  // suite published first.
  const publishedKeys = published.map(key);
  const ownVersions = (versions: PluginVersionChecksums[]) =>
    versions.filter((version) => publishedKeys.includes(key(version)));

  it("lists every version oldest first, the prereleases among them", async () => {
    const versions = await listFrom(0, 500);

    expect(ownVersions(versions).map(key)).toEqual(publishedKeys);

    const dates = versions.map(({ publishedAt }) => publishedAt.getTime());
    expect(dates).toEqual([...dates].sort((a, b) => a - b));
  });

  it("carries the SHA-256 of each module a version was published with", async () => {
    const listed = ownVersions(await listFrom(0, 500));
    expect(listed).toHaveLength(published.length);

    for (const [index, version] of published.entries()) {
      expect(listed[index].uiChecksum).toBe(checksumOf(version.ui));
      expect(listed[index].migrationChecksum).toBe(version.migration && checksumOf(version.migration));
    }

    // Only the second version ships a migration.
    expect(listed.filter(({ migrationChecksum }) => migrationChecksum !== undefined).map(key)).toEqual([key(second)]);
  });

  it("carries no key for a version published without a request token", async () => {
    const listed = ownVersions(await listFrom(0, 500));
    expect(listed).toHaveLength(published.length);

    for (const version of listed) {
      expect(version.apiKeyID).toBeUndefined();
    }
  });

  it("pages through the versions with limit and offset", async () => {
    const versions = await listFrom(0, 500);
    const start = versions.findIndex((version) => key(version) === key(first));
    expect(start).toBeGreaterThanOrEqual(0);

    const page = await pluginVersionChecksumsList(api, undefined, { limit: 2, offset: start });
    expect(page.versions.map(key)).toEqual(versions.slice(start, start + 2).map(key));
    expect(page.total).toBeGreaterThanOrEqual(versions.length);

    // Pages of two versions hold what one page of 500 does.
    expect(ownVersions(await listFrom(start, 2)).map(key)).toEqual(publishedKeys);
  });

  it("returns an empty page past the end", async () => {
    await expect(pluginVersionChecksumsList(api, undefined, { limit: 500, offset: 1000000 })).resolves.toEqual({
      versions: [],
      total: 0,
    });
  });

  it("returns 422 for a page over 500 versions", async () => {
    await expectStatus(pluginVersionChecksumsList(api, undefined, { limit: 501 }), 422);
  });
});
