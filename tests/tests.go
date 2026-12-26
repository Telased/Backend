package tests

import (
	"testing"

	"go.laravel.com/laraveltest"

	"app/bootstrap"
)

// withoutAIProviders keeps a test that forgets aitest from sending the developer's keys to a real model.
// httpclienttest can't: the AI providers use an HTTP client of their own.
var withoutAIProviders = laraveltest.Env(map[string]string{
	// Ollama is the only provider that works without a key...
	"AI_PROVIDER":     "gemini",
	"OLLAMA_URL":      "",
	"OLLAMA_BASE_URL": "",

	"ANTHROPIC_API_KEY":                   "",
	"ELEVENLABS_API_KEY":                  "",
	"GEMINI_API_KEY":                      "",
	"LARAVEL_CLOUD_MODEL_GATEWAY_API_KEY": "",
	"OLLAMA_API_KEY":                      "",
	"OPENAI_API_KEY":                      "",
	"TYPESAFE_API_KEY":                    "",
	"XAI_API_KEY":                         "",
})

func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			"APP_ENV":              "testing",
			"APP_DEBUG":            "true",
			"BCRYPT_ROUNDS":        "4",
			"BROADCAST_CONNECTION": "discard",
			"CACHE_STORE":          "memory",
			"FEATURE_STORE":        "memory",
			"INERTIA_SSR":          "false",
			"MAIL_MAILER":          "log",
			"OTEL_SDK_DISABLED":    "true",
			"QUEUE_CONNECTION":     "sync",
			"SEARCH_ENGINE":        "database",
			"SESSION_DRIVER":       "memory",
			"SMS_SENDER":           "log",
			"WORKFLOW_STORE":       "memory",
			// Nothing listens there, so a test that forgets the weather fake can't reach Open-Meteo...
			"WEATHER_BASE_URL": "http://127.0.0.1:1",
			// The developer's own store rules would change what the tests expect...
			"STORE_MAX_DISCOUNT_PCT": "",
			"CLEARANCE_WINDOW_HOURS": "",
			"CLEARANCE_HOURS":        "",
		}),
		withoutAIProviders,
		laraveltest.RefreshDatabase,
	}, with...)

	return laraveltest.New(t, bootstrap.Options(), with...)
}
