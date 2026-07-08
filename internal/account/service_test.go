package account

import (
	"context"
	"errors"
	"strconv"
	"testing"
)

// fakeStore implementa Store em memoria. Como o Service depende da interface
// (e nao do pgx), as regras de negocio sao testadas sem banco nem Docker.
type fakeStore struct {
	balances    map[string]float64
	transferErr error
	transferred bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{balances: map[string]float64{}}
}

func key(id int64, tipo AccountType) string {
	return string(tipo) + ":" + strconv.FormatInt(id, 10)
}

func (f *fakeStore) seed(id int64, tipo AccountType, saldo float64) {
	f.balances[key(id, tipo)] = saldo
}

func (f *fakeStore) CreatePF(context.Context, CreateAccountRequest) (int64, error) { return 1, nil }
func (f *fakeStore) CreatePJ(context.Context, CreateAccountRequest) (int64, error) { return 1, nil }

func (f *fakeStore) GetBalance(_ context.Context, id int64, tipo AccountType) (float64, error) {
	saldo, ok := f.balances[key(id, tipo)]
	if !ok {
		return 0, ErrNotFound
	}
	return saldo, nil
}

func (f *fakeStore) UpdateBalance(_ context.Context, id int64, tipo AccountType, novo float64) error {
	if _, ok := f.balances[key(id, tipo)]; !ok {
		return ErrNotFound
	}
	f.balances[key(id, tipo)] = novo
	return nil
}

func (f *fakeStore) DeleteAccount(_ context.Context, id int64, tipo AccountType) error {
	if _, ok := f.balances[key(id, tipo)]; !ok {
		return ErrNotFound
	}
	delete(f.balances, key(id, tipo))
	return nil
}

func (f *fakeStore) Transfer(_ context.Context, req TransferRequest) (float64, float64, error) {
	if f.transferErr != nil {
		return 0, 0, f.transferErr
	}
	f.transferred = true
	return f.balances[key(req.FromID, req.FromTipo)] - req.Amount,
		f.balances[key(req.ToID, req.ToTipo)] + req.Amount, nil
}

func TestDeposit(t *testing.T) {
	tests := []struct {
		nome      string
		amount    float64
		tipo      AccountType
		wantSaldo float64
		wantErr   error
	}{
		{"deposito valido soma ao saldo", 500, PessoaFisica, 1500, nil},
		{"valor zero e recusado", 0, PessoaFisica, 0, ErrInvalidAmount},
		{"valor negativo e recusado", -10, PessoaFisica, 0, ErrInvalidAmount},
		{"tipo invalido e recusado", 10, AccountType("xx"), 0, ErrInvalidAccountType},
	}

	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			store := newFakeStore()
			store.seed(1, PessoaFisica, 1000)
			svc := NewService(store)

			resp, err := svc.Deposit(context.Background(), 1, tt.tipo, tt.amount)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("erro = %v, queria %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && resp.Saldo != tt.wantSaldo {
				t.Errorf("saldo = %v, queria %v", resp.Saldo, tt.wantSaldo)
			}
		})
	}
}

func TestWithdraw(t *testing.T) {
	tests := []struct {
		nome      string
		saldo     float64
		amount    float64
		wantSaldo float64
		wantErr   error
	}{
		{"saque dentro do saldo", 1000, 200, 800, nil},
		{"saque exato zera a conta", 1000, 1000, 0, nil},
		{"saque acima do saldo e recusado", 100, 200, 0, ErrInsufficientFunds},
		{"valor negativo e recusado", 100, -5, 0, ErrInvalidAmount},
	}

	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			store := newFakeStore()
			store.seed(1, PessoaFisica, tt.saldo)
			svc := NewService(store)

			resp, err := svc.Withdraw(context.Background(), 1, PessoaFisica, tt.amount)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("erro = %v, queria %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && resp.Saldo != tt.wantSaldo {
				t.Errorf("saldo = %v, queria %v", resp.Saldo, tt.wantSaldo)
			}
		})
	}
}

func TestWithdrawNaoAlteraSaldoQuandoRecusado(t *testing.T) {
	store := newFakeStore()
	store.seed(1, PessoaFisica, 100)
	svc := NewService(store)

	if _, err := svc.Withdraw(context.Background(), 1, PessoaFisica, 500); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("erro = %v, queria ErrInsufficientFunds", err)
	}
	if saldo := store.balances[key(1, PessoaFisica)]; saldo != 100 {
		t.Errorf("saldo mudou apos saque recusado: %v", saldo)
	}
}

func TestTransferValidacoes(t *testing.T) {
	tests := []struct {
		nome    string
		req     TransferRequest
		wantErr error
	}{
		{
			"origem igual ao destino e recusada",
			TransferRequest{FromID: 1, FromTipo: PessoaFisica, ToID: 1, ToTipo: PessoaFisica, Amount: 10},
			ErrSameAccount,
		},
		{
			"mesmo id em tabelas diferentes e permitido",
			TransferRequest{FromID: 1, FromTipo: PessoaFisica, ToID: 1, ToTipo: PessoaJuridica, Amount: 10},
			nil,
		},
		{
			"valor zero e recusado",
			TransferRequest{FromID: 1, FromTipo: PessoaFisica, ToID: 2, ToTipo: PessoaJuridica, Amount: 0},
			ErrInvalidAmount,
		},
		{
			"tipo de origem invalido e recusado",
			TransferRequest{FromID: 1, FromTipo: AccountType("xx"), ToID: 2, ToTipo: PessoaJuridica, Amount: 10},
			ErrInvalidAccountType,
		},
	}

	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			store := newFakeStore()
			store.seed(1, PessoaFisica, 1000)
			store.seed(1, PessoaJuridica, 500)
			store.seed(2, PessoaJuridica, 500)
			svc := NewService(store)

			_, err := svc.Transfer(context.Background(), tt.req)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("erro = %v, queria %v", err, tt.wantErr)
			}
			// Uma requisicao invalida jamais deve chegar ao Store.
			if tt.wantErr != nil && store.transferred {
				t.Error("Store.Transfer foi chamado apesar da validacao ter falhado")
			}
		})
	}
}

func TestCreateAccountValidacoes(t *testing.T) {
	base := func() CreateAccountRequest {
		return CreateAccountRequest{
			Tipo: PessoaFisica, Idade: 30, Celular: "11999999999",
			Categoria: "premium", SaldoInicial: 100,
			NomeCompleto: "Ana Silva", Email: "ana@email.com",
		}
	}

	tests := []struct {
		nome    string
		mutate  func(*CreateAccountRequest)
		wantErr error
	}{
		{"pf completo e valido", func(*CreateAccountRequest) {}, nil},
		{"tipo desconhecido", func(r *CreateAccountRequest) { r.Tipo = "xx" }, ErrInvalidAccountType},
		{"sem nome_completo", func(r *CreateAccountRequest) { r.NomeCompleto = " " }, ErrValidation},
		{"email sem arroba", func(r *CreateAccountRequest) { r.Email = "invalido" }, ErrValidation},
		{"idade zero", func(r *CreateAccountRequest) { r.Idade = 0 }, ErrValidation},
		{"saldo inicial negativo", func(r *CreateAccountRequest) { r.SaldoInicial = -1 }, ErrValidation},
		{"pj sem nome_fantasia", func(r *CreateAccountRequest) {
			r.Tipo, r.NomeCompleto, r.Email = PessoaJuridica, "", ""
			r.EmailCorporativo = "c@x.com"
		}, ErrValidation},
	}

	for _, tt := range tests {
		t.Run(tt.nome, func(t *testing.T) {
			req := base()
			tt.mutate(&req)
			svc := NewService(newFakeStore())

			_, err := svc.CreateAccount(context.Background(), req)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("erro = %v, queria %v", err, tt.wantErr)
			}
		})
	}
}

func TestRound2(t *testing.T) {
	// Os valores de entrada sao os resultados REAIS de aritmetica float64 em
	// runtime. Cuidado: escrever "0.1 + 0.2" aqui nao serviria -- o Go avalia
	// expressoes constantes com precisao arbitraria em tempo de compilacao,
	// entregando exatamente 0.3 e mascarando o erro que queremos cobrir.
	tests := []struct {
		nome string
		in   float64
		want float64
	}{
		{"soma de dez 0.10", 0.9999999999999999, 1},
		{"0.1 + 0.2", 0.30000000000000004, 0.3},
		{"0.3 - 0.1", 0.19999999999999998, 0.2},
		{"arredonda para cima", 1234.567, 1234.57},
		{"arredonda para baixo", 1234.564, 1234.56},
		{"residuo negativo vira zero", -0.001, 0},
	}

	for _, tt := range tests {
		if got := round2(tt.in); got != tt.want {
			t.Errorf("%s: round2(%v) = %v, queria %v", tt.nome, tt.in, got, tt.want)
		}
	}
}

// TestRound2AcumulaSemDeriva reproduz o cenario do Service: somar 0.10 dez
// vezes, arredondando a cada passo como faz o Deposit.
func TestRound2AcumulaSemDeriva(t *testing.T) {
	saldo := 0.0
	for range 10 {
		saldo = round2(saldo + 0.10)
	}
	if saldo != 1.0 {
		t.Errorf("saldo apos dez depositos de 0.10 = %v, queria 1", saldo)
	}
}
