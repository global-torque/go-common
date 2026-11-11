# configurator

Import path: `github.com/global-torque/go-common/configurator/v2`

Loads startup configuration structs from environment variables with
`github.com/kelseyhightower/envconfig`. It also supports `.env` files through
`github.com/joho/godotenv`.

## Use For

- Parsing service config during startup.
- Loading `.env` automatically when present.
- Loading a custom dotenv file through `ENV_FILE`.
- Reusing parsed config instances through `Configurator`.
- Required string env values that must reject blank or whitespace-only input.

## Do Not Use For

- Hot-path config reads or dynamic reloads.
- Long-running refresh loops. `NewConfiguration` may read dotenv files.
- Secret management beyond env loading.

## Configuration Ownership (Onion Model)

Parse configuration once at process startup with `configurator`. Reuse an existing shared component config contract when it fits before defining service-local fields. Do not force unrelated settings into a shared type. Compose that shared config with the service's own settings at the startup boundary, then pass narrow values into inner application and domain packages. Those packages must not call `os.Getenv`, `Parse`, `NewConfigurator`, or read a global configuration object. Existing shared infrastructure constructors may parse their own configuration when startup wiring invokes them.

`NewConfigurator` caches configuration instances for startup wiring. It does not define or transfer ownership of shared config contracts. Reusing a shared contract and caching a parsed instance are separate decisions.

## Key APIs

- `NewConfiguration(conf, prefixes...) error`
- `Parse[T](prefixes ...string) (T, error)`
- `LoadDotEnv() error`
- `NewConfigurator(configs ...Configuration) *Configurator`
- `(*Configurator).Get`, `MustGet`, `New`, `MustNew`, `Print`, `MustPrint`
- `RequiredString`

## Configuration

Use normal `envconfig` struct tags:

```go
type Config struct {
	Host     string `required:"false" default:"localhost" split_words:"true"`
	Port     uint16 `default:"5432" split_words:"true"`
	User     string `required:"true" split_words:"true"`
	Password string `required:"true" split_words:"true"`
}
```

`LoadDotEnv` reads `ENV_FILE` when set. If `ENV_FILE` is empty and `.env`
exists in the current directory, it loads `.env`.

## Wiring Pattern

For one-off startup config:

```go
cfg, err := configurator.Parse[Config]("DB")
if err != nil {
	return err
}
```

For cached startup config:

```go
conf := configurator.NewConfigurator()
cfg, err := conf.New("logger", &LoggerConfig{}, "log")
if err != nil {
	return err
}
```

Compose shared component config with local service settings at startup:

```go
import (
	"github.com/global-torque/go-common/configurator/v2"
	"github.com/global-torque/go-common/queue/v3/pclient"
)

type RebuildConfig struct {
	Workspace configurator.RequiredString `split_words:"true"`
}

func loadStartupConfig() (pclient.Config, RebuildConfig, error) {
	pubsub, err := configurator.Parse[pclient.Config]("PUBSUB")
	if err != nil {
		return pclient.Config{}, RebuildConfig{}, err
	}

	rebuild, err := configurator.Parse[RebuildConfig]("FRONTEND_REBUILD")
	if err != nil {
		return pclient.Config{}, RebuildConfig{}, err
	}

	return pubsub, rebuild, nil
}
```

The `PUBSUB` prefix maps `pclient.Config.ProjectID` to `PUBSUB_PROJECT_ID`; it also preserves the optional `PUBSUB_SERVICE_ACCOUNT_CREDENTIALS` field. Use the parsed values in startup wiring, such as passing `pubsub.ProjectID` and `rebuild.Workspace.String()` to a worker constructor. Reading `pclient.Config` does not require creating a Pub/Sub client. Create that client only when the application needs Pub/Sub operations.

Keep service policy local. For example, trim and reject blank worker values and apply short-ID checks in the service. `pclient.Config.ProjectID` is a plain `string` with `required:"true"`, not `RequiredString`, so that shared contract does not own those worker checks.

Use `RequiredString` when empty strings are not allowed:

```go
type PubSubConfig struct {
	Topic configurator.RequiredString `split_words:"true"`
}
```

## Testing

Use a known empty temporary file to isolate dotenv loading, then set `ENV_FILE` to its path. `ENV_FILE=""` does not disable automatic `.env` loading.

```go
envFile := filepath.Join(t.TempDir(), "empty.env")
if err := os.WriteFile(envFile, nil, 0o600); err != nil {
	t.Fatal(err)
}
t.Setenv("ENV_FILE", envFile)
```

Set `ENV_FILE=.env.tests` when tests should load fixture env values. Existing process environment values take precedence over dotenv values.

## Gotchas

- `MustGet`, `MustNew`, and `MustPrint` panic. Keep them in application startup
  code, not reusable libraries.
- `Configurator.Get` copies cached configs with `copier` and ignores empty
  values.
- `RequiredString` is required by type; do not add redundant `required:"true"`.
