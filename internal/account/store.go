package account

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store abstrai a persistencia de contas. O Service depende desta interface,
// nunca do pgx diretamente, o que permite trocar o backend ou usar um fake
// nos testes.
type Store interface {
	CreatePF(ctx context.Context, req CreateAccountRequest) (int64, error)
	CreatePJ(ctx context.Context, req CreateAccountRequest) (int64, error)
	GetBalance(ctx context.Context, id int64, tipo AccountType) (float64, error)
	UpdateBalance(ctx context.Context, id int64, tipo AccountType, newBalance float64) error
	DeleteAccount(ctx context.Context, id int64, tipo AccountType) error

	// Transfer move Amount da origem para o destino de forma atomica.
	// Vive no Store (e nao no Service) porque exige uma transacao do pgx,
	// e o pool e um detalhe de persistencia que o Service nao conhece.
	Transfer(ctx context.Context, req TransferRequest) (fromBalance, toBalance float64, err error)
}

// Todo SQL e uma constante de compilacao com parametros posicionais ($1, $2...).
// A tabela nunca entra por concatenacao: cada tipo tem sua query literal e a
// selecao acontece num switch (ver pick).
const (
	qCreatePF = `INSERT INTO pessoa_fisica
		(renda_mensal, idade, nome_completo, celular, email, categoria, saldo)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id`

	qCreatePJ = `INSERT INTO pessoa_juridica
		(faturamento, idade, nome_fantasia, celular, email_corporativo, categoria, saldo)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id`

	qGetBalancePF = `SELECT saldo FROM pessoa_fisica WHERE id = $1`
	qGetBalancePJ = `SELECT saldo FROM pessoa_juridica WHERE id = $1`

	// FOR UPDATE trava a linha ate o fim da transacao, impedindo que dois
	// saques concorrentes leiam o mesmo saldo (condicao de corrida TOCTOU).
	qLockBalancePF = `SELECT saldo FROM pessoa_fisica WHERE id = $1 FOR UPDATE`
	qLockBalancePJ = `SELECT saldo FROM pessoa_juridica WHERE id = $1 FOR UPDATE`

	qUpdateBalancePF = `UPDATE pessoa_fisica SET saldo = $1 WHERE id = $2`
	qUpdateBalancePJ = `UPDATE pessoa_juridica SET saldo = $1 WHERE id = $2`

	qDeletePF = `DELETE FROM pessoa_fisica WHERE id = $1`
	qDeletePJ = `DELETE FROM pessoa_juridica WHERE id = $1`
)

// pick escolhe a query literal correspondente ao tipo da conta.
func pick(tipo AccountType, pf, pj string) (string, error) {
	switch tipo {
	case PessoaFisica:
		return pf, nil
	case PessoaJuridica:
		return pj, nil
	default:
		return "", ErrInvalidAccountType
	}
}

// PostgresStore implementa Store sobre um pool do pgx.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// Garante em tempo de compilacao que a implementacao satisfaz a interface.
var _ Store = (*PostgresStore)(nil)

// NewPostgresStore cria o store a partir de um pool ja conectado.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// pgUniqueViolation e o SQLSTATE do Postgres para violacao de UNIQUE.
const pgUniqueViolation = "23505"

// translateErr converte erros do driver em erros de dominio.
func translateErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return ErrDuplicateEmail
	}
	return err
}

// CreatePF insere uma conta de pessoa fisica e devolve o id gerado.
func (s *PostgresStore) CreatePF(ctx context.Context, req CreateAccountRequest) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, qCreatePF,
		req.RendaMensal,
		req.Idade,
		req.NomeCompleto,
		req.Celular,
		req.Email,
		req.Categoria,
		round2(req.SaldoInicial),
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert pessoa_fisica: %w", translateErr(err))
	}
	return id, nil
}

// CreatePJ insere uma conta de pessoa juridica e devolve o id gerado.
func (s *PostgresStore) CreatePJ(ctx context.Context, req CreateAccountRequest) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, qCreatePJ,
		req.Faturamento,
		req.Idade,
		req.NomeFantasia,
		req.Celular,
		req.EmailCorporativo,
		req.Categoria,
		round2(req.SaldoInicial),
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert pessoa_juridica: %w", translateErr(err))
	}
	return id, nil
}

// GetBalance le o saldo atual da conta.
func (s *PostgresStore) GetBalance(ctx context.Context, id int64, tipo AccountType) (float64, error) {
	query, err := pick(tipo, qGetBalancePF, qGetBalancePJ)
	if err != nil {
		return 0, err
	}

	var saldo float64
	if err := s.pool.QueryRow(ctx, query, id).Scan(&saldo); err != nil {
		return 0, fmt.Errorf("select saldo: %w", translateErr(err))
	}
	return saldo, nil
}

// UpdateBalance grava o novo saldo. Se nenhuma linha foi afetada, a conta
// nao existe.
func (s *PostgresStore) UpdateBalance(ctx context.Context, id int64, tipo AccountType, newBalance float64) error {
	query, err := pick(tipo, qUpdateBalancePF, qUpdateBalancePJ)
	if err != nil {
		return err
	}

	tag, err := s.pool.Exec(ctx, query, round2(newBalance), id)
	if err != nil {
		return fmt.Errorf("update saldo: %w", translateErr(err))
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAccount remove a conta. Se nenhuma linha foi afetada, ela nao existia.
func (s *PostgresStore) DeleteAccount(ctx context.Context, id int64, tipo AccountType) error {
	query, err := pick(tipo, qDeletePF, qDeletePJ)
	if err != nil {
		return err
	}

	tag, err := s.pool.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("delete conta: %w", translateErr(err))
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// lockKey produz uma chave de ordenacao total para o par (tipo, id).
// Travar as linhas sempre na mesma ordem evita deadlock quando duas
// transferencias opostas (A->B e B->A) rodam ao mesmo tempo.
func lockKey(id int64, tipo AccountType) string {
	return fmt.Sprintf("%s:%020d", tipo, id)
}

// lockBalance trava a linha da conta dentro da transacao e devolve o saldo.
func lockBalance(ctx context.Context, tx pgx.Tx, id int64, tipo AccountType) (float64, error) {
	query, err := pick(tipo, qLockBalancePF, qLockBalancePJ)
	if err != nil {
		return 0, err
	}

	var saldo float64
	if err := tx.QueryRow(ctx, query, id).Scan(&saldo); err != nil {
		return 0, translateErr(err)
	}
	return saldo, nil
}

// updateBalanceTx grava o saldo dentro da transacao corrente.
func updateBalanceTx(ctx context.Context, tx pgx.Tx, id int64, tipo AccountType, newBalance float64) error {
	query, err := pick(tipo, qUpdateBalancePF, qUpdateBalancePJ)
	if err != nil {
		return err
	}

	tag, err := tx.Exec(ctx, query, round2(newBalance), id)
	if err != nil {
		return translateErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Transfer debita a origem e credita o destino numa unica transacao.
// Qualquer falha no meio do caminho dispara rollback e nenhum saldo muda.
func (s *PostgresStore) Transfer(ctx context.Context, req TransferRequest) (float64, float64, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 0, 0, fmt.Errorf("begin tx: %w", err)
	}
	// Rollback e no-op depois de um Commit bem sucedido.
	defer func() { _ = tx.Rollback(ctx) }()

	// Trava as duas linhas numa ordem determinista antes de ler os saldos.
	var fromBalance, toBalance float64
	if lockKey(req.FromID, req.FromTipo) < lockKey(req.ToID, req.ToTipo) {
		if fromBalance, err = lockBalance(ctx, tx, req.FromID, req.FromTipo); err != nil {
			return 0, 0, fmt.Errorf("lock conta de origem: %w", err)
		}
		if toBalance, err = lockBalance(ctx, tx, req.ToID, req.ToTipo); err != nil {
			return 0, 0, fmt.Errorf("lock conta de destino: %w", err)
		}
	} else {
		if toBalance, err = lockBalance(ctx, tx, req.ToID, req.ToTipo); err != nil {
			return 0, 0, fmt.Errorf("lock conta de destino: %w", err)
		}
		if fromBalance, err = lockBalance(ctx, tx, req.FromID, req.FromTipo); err != nil {
			return 0, 0, fmt.Errorf("lock conta de origem: %w", err)
		}
	}

	// A checagem autoritativa acontece aqui dentro, com as linhas travadas.
	if fromBalance < req.Amount {
		return 0, 0, ErrInsufficientFunds
	}

	newFrom := round2(fromBalance - req.Amount)
	newTo := round2(toBalance + req.Amount)

	if err := updateBalanceTx(ctx, tx, req.FromID, req.FromTipo, newFrom); err != nil {
		return 0, 0, fmt.Errorf("debito na origem: %w", err)
	}
	if err := updateBalanceTx(ctx, tx, req.ToID, req.ToTipo, newTo); err != nil {
		return 0, 0, fmt.Errorf("credito no destino: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("commit tx: %w", err)
	}

	return newFrom, newTo, nil
}
