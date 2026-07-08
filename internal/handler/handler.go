// Package handler expoe o dominio de contas via HTTP: decodifica JSON,
// traduz erros de dominio em status codes e escreve as respostas.
package handler

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/msixel/servidor-csrf/internal/account"
)

// maxBodyBytes limita o corpo das requisicoes (1 MiB) para evitar que um
// cliente malicioso force o servidor a alocar memoria sem limite.
const maxBodyBytes = 1 << 20

// Handler agrega as dependencias necessarias para atender as rotas.
type Handler struct {
	svc    *account.Service
	logger *slog.Logger
}

// New constroi o Handler.
func New(svc *account.Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

// errorResponse e o formato unico de erro devolvido pela API.
type errorResponse struct {
	Error string `json:"error"`
}

// BindRoutes registra todas as rotas da aplicacao no router recebido.
func (h *Handler) BindRoutes(r chi.Router) {
	r.NotFound(h.notFound)
	r.MethodNotAllowed(h.methodNotAllowed)

	r.Get("/health", h.Health)

	// Metodo seguro: o gorilla/csrf nao valida token em GET, apenas emite o
	// cookie e disponibiliza o token no contexto da requisicao.
	r.Get("/csrf-token", h.GetCSRFToken)

	r.Post("/conta", h.CreateAccount)
	r.Get("/conta/{id}/saldo", h.GetBalance)
	r.Post("/conta/{id}/deposito", h.Deposit)
	r.Post("/conta/{id}/saque", h.Withdraw)
	r.Post("/conta/transferencia", h.Transfer)
	r.Delete("/conta/{id}", h.CloseAccount)
}

// writeJSON serializa v como JSON com o status informado.
func (h *Handler) writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)

	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// O status ja foi enviado; so resta registrar a falha.
		h.logger.ErrorContext(r.Context(), "falha ao serializar resposta",
			slog.String("erro", err.Error()),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)
	}
}

// writeError responde no formato {"error": "..."}.
func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	h.writeJSON(w, r, status, errorResponse{Error: msg})
}

// respondError traduz um erro de dominio no par (status, mensagem) adequado.
// Erros inesperados viram 500 com mensagem generica -- o detalhe real vai
// para o log, nunca para o cliente.
func (h *Handler) respondError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	// Mantem o detalhe do campo que falhou ("dados invalidos: celular e obrigatorio").
	case errors.Is(err, account.ErrValidation),
		errors.Is(err, account.ErrInvalidAccountType):
		h.writeError(w, r, http.StatusBadRequest, err.Error())

	case errors.Is(err, account.ErrInvalidAmount):
		h.writeError(w, r, http.StatusBadRequest, account.ErrInvalidAmount.Error())

	case errors.Is(err, account.ErrSameAccount):
		h.writeError(w, r, http.StatusBadRequest, account.ErrSameAccount.Error())

	case errors.Is(err, account.ErrNotFound):
		h.writeError(w, r, http.StatusNotFound, account.ErrNotFound.Error())

	case errors.Is(err, account.ErrInsufficientFunds):
		h.writeError(w, r, http.StatusUnprocessableEntity, account.ErrInsufficientFunds.Error())

	case errors.Is(err, account.ErrDuplicateEmail):
		h.writeError(w, r, http.StatusConflict, account.ErrDuplicateEmail.Error())

	default:
		h.logger.ErrorContext(r.Context(), "erro interno ao processar requisicao",
			slog.String("erro", err.Error()),
			slog.String("metodo", r.Method),
			slog.String("rota", r.URL.Path),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)
		h.writeError(w, r, http.StatusInternalServerError, "erro interno do servidor")
	}
}

// decodeJSON le o corpo da requisicao como JSON, com limite de tamanho.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	return json.NewDecoder(r.Body).Decode(dst)
}

// decodeOptionalJSON aceita corpo vazio (usado no DELETE, onde o tipo tambem
// pode vir por query string).
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	err := decodeJSON(w, r, dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// parseID extrai e valida o {id} da URL.
func parseID(r *http.Request) (int64, error) {
	raw := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, errors.New("id invalido: deve ser um numero inteiro")
	}
	return id, nil
}

// Health e um endpoint simples de liveness.
func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	h.writeJSON(w, r, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) notFound(w http.ResponseWriter, r *http.Request) {
	h.writeError(w, r, http.StatusNotFound, "rota nao encontrada")
}

func (h *Handler) methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	h.writeError(w, r, http.StatusMethodNotAllowed, "metodo nao permitido para esta rota")
}

// CreateAccount trata POST /conta.
func (h *Handler) CreateAccount(w http.ResponseWriter, r *http.Request) {
	var req account.CreateAccountRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "corpo JSON invalido")
		return
	}

	resp, err := h.svc.CreateAccount(r.Context(), req)
	if err != nil {
		h.respondError(w, r, err)
		return
	}

	h.writeJSON(w, r, http.StatusCreated, resp)
}

// GetBalance trata GET /conta/{id}/saldo?tipo=pf.
// Por ser um metodo seguro sem corpo, o tipo chega pela query string.
func (h *Handler) GetBalance(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	tipo := account.AccountType(r.URL.Query().Get("tipo"))
	if tipo == "" {
		h.writeError(w, r, http.StatusBadRequest, `informe o tipo da conta na query string: ?tipo=pf ou ?tipo=pj`)
		return
	}

	resp, err := h.svc.GetBalance(r.Context(), id, tipo)
	if err != nil {
		h.respondError(w, r, err)
		return
	}

	h.writeJSON(w, r, http.StatusOK, resp)
}

// Deposit trata POST /conta/{id}/deposito.
func (h *Handler) Deposit(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	var req account.DepositRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "corpo JSON invalido")
		return
	}

	resp, err := h.svc.Deposit(r.Context(), id, req.Tipo, req.Amount)
	if err != nil {
		h.respondError(w, r, err)
		return
	}

	h.writeJSON(w, r, http.StatusOK, resp)
}

// Withdraw trata POST /conta/{id}/saque.
func (h *Handler) Withdraw(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	var req account.WithdrawRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "corpo JSON invalido")
		return
	}

	resp, err := h.svc.Withdraw(r.Context(), id, req.Tipo, req.Amount)
	if err != nil {
		h.respondError(w, r, err)
		return
	}

	h.writeJSON(w, r, http.StatusOK, resp)
}

// Transfer trata POST /conta/transferencia.
func (h *Handler) Transfer(w http.ResponseWriter, r *http.Request) {
	var req account.TransferRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "corpo JSON invalido")
		return
	}

	resp, err := h.svc.Transfer(r.Context(), req)
	if err != nil {
		h.respondError(w, r, err)
		return
	}

	h.writeJSON(w, r, http.StatusOK, resp)
}

// CloseAccount trata DELETE /conta/{id}. O tipo pode vir no corpo JSON
// ({"tipo":"pf"}) ou na query string (?tipo=pf).
func (h *Handler) CloseAccount(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		h.writeError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	var req struct {
		Tipo account.AccountType `json:"tipo"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "corpo JSON invalido")
		return
	}

	tipo := req.Tipo
	if tipo == "" {
		tipo = account.AccountType(r.URL.Query().Get("tipo"))
	}
	if tipo == "" {
		h.writeError(w, r, http.StatusBadRequest, `informe o tipo da conta no corpo {"tipo":"pf"} ou na query ?tipo=pf`)
		return
	}

	resp, err := h.svc.CloseAccount(r.Context(), id, tipo)
	if err != nil {
		h.respondError(w, r, err)
		return
	}

	h.writeJSON(w, r, http.StatusOK, resp)
}
