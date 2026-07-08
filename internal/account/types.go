// Package account contem o dominio de contas bancarias: tipos, persistencia
// (Store) e regras de negocio (Service).
package account

import "errors"

// AccountType discrimina qual das duas tabelas ("pessoa_fisica" ou
// "pessoa_juridica") atende a requisicao. Como cada tabela tem seu proprio
// BIGSERIAL, o par (id, tipo) e a chave logica de uma conta.
type AccountType string

const (
	PessoaFisica   AccountType = "pf"
	PessoaJuridica AccountType = "pj"
)

// IsValid reporta se o tipo recebido no JSON e um dos dois suportados.
func (t AccountType) IsValid() bool {
	return t == PessoaFisica || t == PessoaJuridica
}

// Erros de dominio. Os handlers usam errors.Is para traduzi-los em status HTTP.
var (
	ErrNotFound           = errors.New("conta nao encontrada")
	ErrInsufficientFunds  = errors.New("saldo insuficiente")
	ErrInvalidAmount      = errors.New("o valor deve ser maior que zero")
	ErrInvalidAccountType = errors.New(`tipo de conta invalido: use "pf" ou "pj"`)
	ErrSameAccount        = errors.New("conta de origem e destino devem ser diferentes")
	ErrDuplicateEmail     = errors.New("email ja cadastrado")
	ErrValidation         = errors.New("dados invalidos")
)

// CreateAccountRequest e o corpo de POST /conta. Os campos exclusivos de cada
// tipo sao opcionais no JSON e validados no Service conforme o campo Tipo.
type CreateAccountRequest struct {
	Tipo AccountType `json:"tipo"` // "pf" ou "pj"

	// Campos compartilhados
	Idade        int     `json:"idade"`
	Celular      string  `json:"celular"`
	Categoria    string  `json:"categoria"`
	SaldoInicial float64 `json:"saldo_inicial"`

	// Exclusivos de pessoa fisica
	NomeCompleto string  `json:"nome_completo,omitempty"`
	Email        string  `json:"email,omitempty"`
	RendaMensal  float64 `json:"renda_mensal,omitempty"`

	// Exclusivos de pessoa juridica
	NomeFantasia     string  `json:"nome_fantasia,omitempty"`
	EmailCorporativo string  `json:"email_corporativo,omitempty"`
	Faturamento      float64 `json:"faturamento,omitempty"`
}

// BalanceResponse e a representacao canonica de "uma conta e seu saldo".
// Serve tanto para GET /conta/{id}/saldo quanto para as respostas de
// criacao, deposito e saque.
type BalanceResponse struct {
	ID    int64       `json:"id"`
	Tipo  AccountType `json:"tipo"`
	Saldo float64     `json:"saldo"`
}

// DepositRequest e o corpo de POST /conta/{id}/deposito.
type DepositRequest struct {
	Tipo   AccountType `json:"tipo"`
	Amount float64     `json:"amount"`
}

// WithdrawRequest e o corpo de POST /conta/{id}/saque.
type WithdrawRequest struct {
	Tipo   AccountType `json:"tipo"`
	Amount float64     `json:"amount"`
}

// TransferRequest e o corpo de POST /conta/transferencia. Origem e destino
// podem estar em tabelas diferentes, por isso cada lado carrega seu tipo.
type TransferRequest struct {
	FromID   int64       `json:"from_id"`
	FromTipo AccountType `json:"from_tipo"`
	ToID     int64       `json:"to_id"`
	ToTipo   AccountType `json:"to_tipo"`
	Amount   float64     `json:"amount"`
}

// TransferResponse devolve os saldos ja atualizados das duas pontas.
type TransferResponse struct {
	From   BalanceResponse `json:"from"`
	To     BalanceResponse `json:"to"`
	Amount float64         `json:"amount"`
}

// CloseAccountResponse confirma o encerramento da conta.
type CloseAccountResponse struct {
	ID      int64       `json:"id"`
	Tipo    AccountType `json:"tipo"`
	Message string      `json:"message"`
}
