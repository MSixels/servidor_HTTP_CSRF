// Servidor HTTP de operacoes bancarias com protecao CSRF.
//
// Camadas: handler (HTTP) -> service (regras) -> store (PostgreSQL).
package main

import (
	"context"
	"embed"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alexedwards/scs/pgxstore"
	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/csrf"
	"github.com/joho/godotenv"

	"github.com/msixel/servidor-csrf/internal/account"
	"github.com/msixel/servidor-csrf/internal/db"
	"github.com/msixel/servidor-csrf/internal/handler"
)

// As migrations viajam dentro do binario: os arquivos .sql sao a unica fonte
// da verdade do schema, sem duplicar SQL em codigo Go.
//
//go:embed migrations/*.sql
var migrationsFS embed.FS

// csrfKeyLen e o tamanho exigido pela chave de autenticacao do gorilla/csrf.
const csrfKeyLen = 32

func main() {
	if err := run(); err != nil {
		slog.Error("falha fatal na inicializacao", slog.String("erro", err.Error()))
		os.Exit(1)
	}
}

// run concentra a inicializacao para que os defers rodem antes do os.Exit.
func run() error {
	// .env e opcional: em producao as variaveis vem do ambiente.
	envLoaded := godotenv.Load() == nil

	logger := newLogger(os.Getenv("APP_ENV"))
	slog.SetDefault(logger)

	if envLoaded {
		logger.Info("variaveis carregadas do arquivo .env")
	} else {
		logger.Info("arquivo .env nao encontrado, usando variaveis do ambiente")
	}

	isProd := os.Getenv("APP_ENV") == "production"

	csrfKey := []byte(os.Getenv("CSRF_SECRET"))
	if len(csrfKey) != csrfKeyLen {
		return errors.New("CSRF_SECRET deve ter exatamente 32 bytes")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Contexto cancelado por SIGINT/SIGTERM, usado no shutdown gracioso.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 1. Banco de dados + migrations.
	pool, err := db.Connect(ctx, db.ConfigFromEnv(), logger)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := db.RunMigrations(ctx, pool, migrationsFS, "migrations", logger); err != nil {
		return err
	}

	// 2. Camadas de dominio.
	store := account.NewPostgresStore(pool)
	svc := account.NewService(store)
	h := handler.New(svc, logger)

	// 3. Sessoes (scs) persistidas na tabela "sessions".
	// O gorilla/csrf nao depende disso -- ele guarda o token num cookie
	// criptografado proprio. A sessao fica pronta para autenticacao futura.
	sessionManager := scs.New()
	sessionManager.Store = pgxstore.New(pool)
	sessionManager.Lifetime = 12 * time.Hour
	sessionManager.Cookie.Name = "session_id"
	sessionManager.Cookie.HttpOnly = true
	sessionManager.Cookie.SameSite = http.SameSiteStrictMode
	sessionManager.Cookie.Secure = isProd

	// 4. Protecao CSRF aplicada ao router inteiro.
	csrfMiddleware := csrf.Protect(
		csrfKey,
		csrf.Secure(isProd), // cookie so trafega em HTTPS quando em producao
		csrf.HttpOnly(false),
		csrf.SameSite(csrf.SameSiteStrictMode),
		csrf.Path("/"),
		csrf.ErrorHandler(handler.CSRFErrorHandler(logger)),
	)

	// 5. Router e middlewares. A ordem importa: RequestID antes do logger
	// (para carimbar o id), Recoverer antes das rotas, e o CSRF por ultimo,
	// envolvendo todos os handlers.
	//
	// middleware.RealIP foi omitido de proposito: ele sobrescreve r.RemoteAddr
	// com o header X-Forwarded-For sem verificar se ha um proxy confiavel na
	// frente, o que permite spoofing de IP (GHSA-3fxj-6jh8-hvhx).
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(requestLogger(logger))
	r.Use(middleware.Recoverer)
	r.Use(sessionManager.LoadAndSave)

	// A partir da v1.7, o gorilla/csrf assume que toda requisicao chega por
	// HTTPS e, na ausencia do header Origin, exige um Referer de mesma origem.
	// Em desenvolvimento servimos HTTP puro (sem Referer, ex.: curl), entao
	// marcamos a requisicao como plaintext para pular essa checagem.
	// Em producao ela permanece ativa -- e a defesa contra man-in-the-middle.
	if !isProd {
		r.Use(plaintextHTTP)
	}

	r.Use(csrfMiddleware)

	h.BindRoutes(r)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// 6. Sobe o servidor numa goroutine e aguarda o sinal de parada.
	errCh := make(chan error, 1)
	go func() {
		logger.Info("servidor http escutando",
			slog.String("endereco", srv.Addr),
			slog.String("ambiente", cmp(isProd, "production", "development")),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("sinal de encerramento recebido, finalizando conexoes")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}

	logger.Info("servidor encerrado com sucesso")
	return nil
}

// plaintextHTTP sinaliza ao gorilla/csrf que a requisicao chegou por HTTP puro,
// desativando a exigencia de Origin/Referer de mesma origem. Usado apenas fora
// de producao (ver comentario na montagem do router).
func plaintextHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, csrf.PlaintextHTTPRequest(r))
	})
}

// newLogger devolve um slog.Logger: JSON em producao, texto legivel em dev.
func newLogger(appEnv string) *slog.Logger {
	if appEnv == "production" {
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// requestLogger e o log de acesso estruturado. Substitui middleware.Logger do
// chi (que escreve texto colorido via package log) para manter um unico
// formato estruturado com slog, conforme exigido pelos requisitos.
func requestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

			defer func() {
				logger.InfoContext(r.Context(), "requisicao http",
					slog.String("metodo", r.Method),
					slog.String("rota", r.URL.Path),
					slog.Int("status", ww.Status()),
					slog.Int("bytes", ww.BytesWritten()),
					slog.String("duracao", time.Since(start).String()),
					slog.String("request_id", middleware.GetReqID(r.Context())),
				)
			}()

			next.ServeHTTP(ww, r)
		})
	}
}

// cmp e um ternario auxiliar para deixar o log de startup legivel.
func cmp(cond bool, ifTrue, ifFalse string) string {
	if cond {
		return ifTrue
	}
	return ifFalse
}
