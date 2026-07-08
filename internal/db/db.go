// Package db concentra a conexao com o PostgreSQL e o runner de migrations.
package db

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Config agrupa os parametros de conexao lidos do ambiente.
type Config struct {
	User     string
	Password string
	Host     string
	Port     string
	Name     string
	SSLMode  string
}

// ConfigFromEnv monta a Config a partir das variaveis de ambiente,
// aplicando defaults apenas para valores nao sensiveis.
func ConfigFromEnv() Config {
	cfg := Config{
		User:     os.Getenv("DB_USER"),
		Password: os.Getenv("DB_PASSWORD"),
		Host:     os.Getenv("DB_HOST"),
		Port:     os.Getenv("DB_PORT"),
		Name:     os.Getenv("DB_NAME"),
		SSLMode:  os.Getenv("DB_SSLMODE"),
	}
	if cfg.Host == "" {
		cfg.Host = "localhost"
	}
	if cfg.Port == "" {
		cfg.Port = "5432"
	}
	if cfg.SSLMode == "" {
		cfg.SSLMode = "disable"
	}
	return cfg
}

// DSN constroi a connection string. url.UserPassword cuida do escape de
// caracteres especiais na senha, evitando uma DSN malformada.
func (c Config) DSN() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.User, c.Password),
		Host:   c.Host + ":" + c.Port,
		Path:   "/" + c.Name,
	}
	q := u.Query()
	q.Set("sslmode", c.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// Validate garante que as credenciais obrigatorias vieram do ambiente.
func (c Config) Validate() error {
	if c.User == "" || c.Password == "" || c.Name == "" {
		return fmt.Errorf("DB_USER, DB_PASSWORD e DB_NAME sao obrigatorios")
	}
	return nil
}

// Connect abre o pool de conexoes e valida com um Ping.
func Connect(ctx context.Context, cfg Config, logger *slog.Logger) (*pgxpool.Pool, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	poolCfg, err := pgxpool.ParseConfig(cfg.DSN())
	if err != nil {
		return nil, fmt.Errorf("parse da DSN: %w", err)
	}

	poolCfg.MaxConns = 10
	poolCfg.MinConns = 1
	poolCfg.MaxConnLifetime = time.Hour
	poolCfg.MaxConnIdleTime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("criacao do pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping no banco: %w", err)
	}

	logger.Info("conexao com o postgres estabelecida",
		slog.String("host", cfg.Host),
		slog.String("port", cfg.Port),
		slog.String("database", cfg.Name),
	)

	return pool, nil
}

// RunMigrations executa, em ordem lexicografica, todos os arquivos .sql do
// diretorio informado. Os scripts sao idempotentes (CREATE TABLE IF NOT EXISTS),
// entao podem rodar a cada boot sem controle de versao.
//
// pool.Exec sem argumentos usa o simple protocol do Postgres, o que permite
// multiplos statements num mesmo arquivo (caso da migration 003).
func RunMigrations(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, dir string, logger *slog.Logger) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return fmt.Errorf("leitura do diretorio de migrations: %w", err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	if len(names) == 0 {
		return fmt.Errorf("nenhuma migration encontrada em %q", dir)
	}

	for _, name := range names {
		content, err := fs.ReadFile(fsys, dir+"/"+name)
		if err != nil {
			return fmt.Errorf("leitura da migration %s: %w", name, err)
		}

		if _, err := pool.Exec(ctx, string(content)); err != nil {
			return fmt.Errorf("execucao da migration %s: %w", name, err)
		}

		logger.Info("migration aplicada", slog.String("arquivo", name))
	}

	logger.Info("migrations concluidas", slog.Int("total", len(names)))
	return nil
}
