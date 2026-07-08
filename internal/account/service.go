package account

import (
	"context"
	"fmt"
	"strings"
)

// Service concentra as regras de negocio. Ele nao conhece HTTP nem SQL:
// recebe DTOs, valida, orquestra o Store e devolve erros de dominio.
type Service struct {
	store Store
}

// NewService injeta a dependencia de persistencia.
func NewService(store Store) *Service {
	return &Service{store: store}
}

// invalid monta um erro de validacao encadeado em ErrValidation, para que o
// handler possa detecta-lo com errors.Is e responder 400.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, args...))
}

// validateID rejeita ids nao positivos antes de ir ao banco.
func validateID(id int64, campo string) error {
	if id <= 0 {
		return invalid("%s deve ser um inteiro positivo", campo)
	}
	return nil
}

// validateAmount aplica a regra "valor sempre maior que zero", comum a
// deposito, saque e transferencia.
func validateAmount(amount float64) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	return nil
}

// validateCreate confere os campos obrigatorios de acordo com o tipo da conta.
func validateCreate(req CreateAccountRequest) error {
	if !req.Tipo.IsValid() {
		return ErrInvalidAccountType
	}
	if req.Idade <= 0 {
		return invalid("idade deve ser maior que zero")
	}
	if strings.TrimSpace(req.Celular) == "" {
		return invalid("celular e obrigatorio")
	}
	if strings.TrimSpace(req.Categoria) == "" {
		return invalid("categoria e obrigatoria")
	}
	if req.SaldoInicial < 0 {
		return invalid("saldo_inicial nao pode ser negativo")
	}

	switch req.Tipo {
	case PessoaFisica:
		if strings.TrimSpace(req.NomeCompleto) == "" {
			return invalid("nome_completo e obrigatorio para tipo pf")
		}
		if !strings.Contains(req.Email, "@") {
			return invalid("email e obrigatorio e deve ser valido para tipo pf")
		}
		if req.RendaMensal < 0 {
			return invalid("renda_mensal nao pode ser negativa")
		}
	case PessoaJuridica:
		if strings.TrimSpace(req.NomeFantasia) == "" {
			return invalid("nome_fantasia e obrigatorio para tipo pj")
		}
		if !strings.Contains(req.EmailCorporativo, "@") {
			return invalid("email_corporativo e obrigatorio e deve ser valido para tipo pj")
		}
		if req.Faturamento < 0 {
			return invalid("faturamento nao pode ser negativo")
		}
	}

	return nil
}

// CreateAccount valida os campos exigidos pelo tipo e insere na tabela correta.
func (s *Service) CreateAccount(ctx context.Context, req CreateAccountRequest) (*BalanceResponse, error) {
	if err := validateCreate(req); err != nil {
		return nil, err
	}

	var (
		id  int64
		err error
	)
	switch req.Tipo {
	case PessoaFisica:
		id, err = s.store.CreatePF(ctx, req)
	case PessoaJuridica:
		id, err = s.store.CreatePJ(ctx, req)
	}
	if err != nil {
		return nil, err
	}

	return &BalanceResponse{ID: id, Tipo: req.Tipo, Saldo: round2(req.SaldoInicial)}, nil
}

// GetBalance devolve o saldo corrente da conta.
func (s *Service) GetBalance(ctx context.Context, id int64, tipo AccountType) (*BalanceResponse, error) {
	if !tipo.IsValid() {
		return nil, ErrInvalidAccountType
	}
	if err := validateID(id, "id"); err != nil {
		return nil, err
	}

	saldo, err := s.store.GetBalance(ctx, id, tipo)
	if err != nil {
		return nil, err
	}

	return &BalanceResponse{ID: id, Tipo: tipo, Saldo: saldo}, nil
}

// Deposit soma o valor ao saldo atual.
func (s *Service) Deposit(ctx context.Context, id int64, tipo AccountType, amount float64) (*BalanceResponse, error) {
	if !tipo.IsValid() {
		return nil, ErrInvalidAccountType
	}
	if err := validateID(id, "id"); err != nil {
		return nil, err
	}
	if err := validateAmount(amount); err != nil {
		return nil, err
	}

	saldo, err := s.store.GetBalance(ctx, id, tipo)
	if err != nil {
		return nil, err
	}

	novoSaldo := round2(saldo + amount)
	if err := s.store.UpdateBalance(ctx, id, tipo, novoSaldo); err != nil {
		return nil, err
	}

	return &BalanceResponse{ID: id, Tipo: tipo, Saldo: novoSaldo}, nil
}

// Withdraw subtrai o valor do saldo, recusando a operacao se nao houver fundos.
func (s *Service) Withdraw(ctx context.Context, id int64, tipo AccountType, amount float64) (*BalanceResponse, error) {
	if !tipo.IsValid() {
		return nil, ErrInvalidAccountType
	}
	if err := validateID(id, "id"); err != nil {
		return nil, err
	}
	if err := validateAmount(amount); err != nil {
		return nil, err
	}

	saldo, err := s.store.GetBalance(ctx, id, tipo)
	if err != nil {
		return nil, err
	}

	if saldo < amount {
		return nil, ErrInsufficientFunds
	}

	novoSaldo := round2(saldo - amount)
	if err := s.store.UpdateBalance(ctx, id, tipo, novoSaldo); err != nil {
		return nil, err
	}

	return &BalanceResponse{ID: id, Tipo: tipo, Saldo: novoSaldo}, nil
}

// Transfer valida as pontas e delega a movimentacao atomica ao Store.
// A checagem de saldo definitiva acontece dentro da transacao, com as linhas
// travadas por FOR UPDATE.
func (s *Service) Transfer(ctx context.Context, req TransferRequest) (*TransferResponse, error) {
	if !req.FromTipo.IsValid() {
		return nil, fmt.Errorf("from_tipo: %w", ErrInvalidAccountType)
	}
	if !req.ToTipo.IsValid() {
		return nil, fmt.Errorf("to_tipo: %w", ErrInvalidAccountType)
	}
	if err := validateID(req.FromID, "from_id"); err != nil {
		return nil, err
	}
	if err := validateID(req.ToID, "to_id"); err != nil {
		return nil, err
	}
	if err := validateAmount(req.Amount); err != nil {
		return nil, err
	}
	if req.FromID == req.ToID && req.FromTipo == req.ToTipo {
		return nil, ErrSameAccount
	}

	fromBalance, toBalance, err := s.store.Transfer(ctx, req)
	if err != nil {
		return nil, err
	}

	return &TransferResponse{
		From:   BalanceResponse{ID: req.FromID, Tipo: req.FromTipo, Saldo: fromBalance},
		To:     BalanceResponse{ID: req.ToID, Tipo: req.ToTipo, Saldo: toBalance},
		Amount: round2(req.Amount),
	}, nil
}

// CloseAccount encerra (remove) a conta.
func (s *Service) CloseAccount(ctx context.Context, id int64, tipo AccountType) (*CloseAccountResponse, error) {
	if !tipo.IsValid() {
		return nil, ErrInvalidAccountType
	}
	if err := validateID(id, "id"); err != nil {
		return nil, err
	}

	if err := s.store.DeleteAccount(ctx, id, tipo); err != nil {
		return nil, err
	}

	return &CloseAccountResponse{ID: id, Tipo: tipo, Message: "conta encerrada com sucesso"}, nil
}
