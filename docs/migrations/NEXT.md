# Upgrading to NEXT

A project now holds instances of plugins, and no longer beats, scenes, layers and cells. Their routes, their client functions and the AI suggestions are gone, and the migrations delete their rows.

## Do I need to act?

**Required** for a client that creates projects: `POST /v1/projects` no longer answers the `layers` of the new project, and the v1 client refuses an answer without them. Upgrade `@a-novel/service-narrative-engine-rest` before you deploy the service.

**Required** for a client that reads or writes the content of a project: none of those routes remains.

**Required** for a deployment that holds content worth keeping: back the database up first. The migrations drop it for good.

**No** for a client that only lists, reads, edits or deletes projects and their logos: those routes answer as before.

## Upgrade the client before the service

The v1 client validates a new project against a schema that requires `layers`. Against the new service, the project is stored and `projectCreate` throws, so a user who tries again creates it twice. The new client reads the projects of both services, so it goes first:

1. Install the new version of `@a-novel/service-narrative-engine-rest`, and deploy the application that uses it.
2. Deploy the service.

`projectCreate` now returns a `Project`, and the `ProjectComposer` type is gone:

```diff
-const { layers, ...project }: ProjectComposer = await projectCreate(api, accessToken, fields);
+const project: Project = await projectCreate(api, accessToken, fields);
```

A `Project` also carries `defaultInstanceID`, the instance it opens on. It is absent until the project holds one.

## Move from the v1 content to instances

A project is a set of instances. Each one pins a version of a plugin and stores one JSON document, which the service bounds and never interprets: the plugin defines its shape.

| v1                                                                      | Now                                                                  |
| ----------------------------------------------------------------------- | -------------------------------------------------------------------- |
| `/v1/beat*`, `/v1/scene*`, `/v1/layer*`                                 | `/v1/instance`, `/v1/instances`                                      |
| `/v1/cell`, `/v1/cells`                                                 | `PUT /v1/instance/content`                                           |
| `GET /v1/project/stream`                                                | `GET /v1/instances`, then `GET /v1/instance` for the content of each |
| `/v1/generation*`, `/v1/beat/recap`, `/v1/cell/recap`, `/v1/manuscript` | Removed, with no replacement                                         |

The client follows the routes: `instanceCreate`, `instanceContentUpdate` and their siblings replace the functions of each content type.

## Deploy the service

The migrations drop the `beats`, `scenes`, `layers` and `cells` tables. Projects keep their title, premise, language, tags, genres and logo, and their stored size restarts from zero. Reverting the migrations creates the tables again, empty: only a backup brings the content back.

The v1 service writes to those tables when it creates a project. From the migrations until its last replica stops, creating a project answers 500. Listing, reading, editing and deleting projects keep working.

Upgrade JSON Keys to v2.20.0 first. The service no longer calls GenAI, so these settings have no effect and can go once no v1 replica runs:

- `SERVICE_GENAI_HOST`, `SERVICE_GENAI_PORT`, `SERVICE_GENAI_TLS` and `SERVICE_GENAI_TOKEN_PATH`
- `REST_RATE_LIMIT_GENERATION` and `REST_RATE_LIMIT_GENERATION_READ`
- `REST_MAX_STREAM_DURATION` and `REST_MAX_STREAMS_PER_CALLER`
- `MAX_CONCURRENT_PROJECT_READS`

No new setting is required. The [README](../../README.md#deploying) lists the caps of the documents and the limits of the new routes.

## Notes

The service also holds the plugin registry, which signed-in users read under `/v1/plugin*`. Only a system API key of JSON Keys publishes to it.
