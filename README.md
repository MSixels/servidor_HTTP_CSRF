# Servidor HTTP em Golang com Proteção CSRF

Servidor HTTP em Go que gerencia operações bancárias simples (criação de conta, consulta de saldo, depósito, saque, transferência e encerramento), com **todos os dados persistidos em PostgreSQL** e **todas as operações de escrita protegidas por token CSRF**.

Desafio prático do módulo *Conceitos Avançados de HTTP Servers* — formação Go da Rocketseat.

---

## Índice

- [Objetivo](#objetivo)
- [Tecnologias utilizadas](#tecnologias-utilizadas)
- [Arquitetura](#arquitetura)
- [Como rodar](#como-rodar)
- [Como obter e usar o token CSRF](#como-obter-e-usar-o-token-csrf)
- [Documentação dos endpoints](#documentação-dos-endpoints)
- [Estrutura das tabelas](#estrutura-das-tabelas)
- [Códigos de status](#códigos-de-status)
- [Testes](#testes)

---

## Objetivo

Construir um servidor HTTP que:

- Gerencia contas bancárias de dois tipos de cliente: **pessoa física** (`pf`) e **pessoa jurídica** (`pj`);
- Persiste tudo em PostgreSQL, sem estado em memória;
- Expõe 6 rotas bancárias + 1 rota para emissão do token CSRF;
- Protege **todas** as operações que alteram estado (`POST`, `DELETE`) com token CSRF;
- Responde **sempre** em JSON, inclusive nos erros;
- Executa a transferência como **transação atômica** — ou os dois lados mudam, ou nenhum muda.

---

## Tecnologias utilizadas

| Biblioteca | Uso |
|---|---|
| [go-chi/chi/v5](https://github.com/go-chi/chi) | Roteador HTTP e middlewares |
| [jackc/pgx/v5](https://github.com/jackc/pgx) + `pgxpool` | Driver PostgreSQL e pool de conexões |
| [gorilla/csrf](https://github.com/gorilla/csrf) | Proteção CSRF (cookie criptografado + token mascarado) |
| [alexedwards/scs/v2](https://github.com/alexedwards/scs) + `pgxstore` | Gerenciamento de sessão persistido no Postgres |
| [joho/godotenv](https://github.com/joho/godotenv) | Carregamento do `.env` |
| `log/slog` | Logging estruturado (stdlib) |
| `encoding/json` | Serialização das respostas (stdlib) |
| `embed` | Migrations SQL embarcadas no binário (stdlib) |

Go 1.26 · PostgreSQL 16 (Alpine, via Docker Compose)

---

## Arquitetura

Três camadas, com dependências apontando sempre para dentro:

```
HTTP  →  handler  →  service  →  store  →  PostgreSQL
             │          │          │
      decodifica    valida     SQL com
      JSON, mapeia  regras de  parâmetros
      erro→status   negócio    posicionais
```

- **`handler`** conhece HTTP (status, JSON, headers). Não conhece SQL.
- **`service`** conhece as regras de negócio (saldo suficiente, valor > 0). Não conhece HTTP nem SQL.
- **`store`** conhece SQL. `Store` é uma *interface*, então o service pode ser testado com um fake, sem banco.

```
servidor-csrf/
├── main.go                     # composition root: env, DB, middlewares, rotas
├── docker-compose.yml
├── .env / .env.example
├── migrations/
│   ├── 001_create_pessoa_fisica.sql
│   ├── 002_create_pessoa_juridica.sql
│   └── 003_create_sessions.sql
└── internal/
    ├── db/db.go                # pool, DSN, runner de migrations
    ├── account/
    │   ├── types.go            # DTOs, AccountType, erros de domínio
    │   ├── money.go            # arredondamento monetário
    │   ├── store.go            # interface Store + PostgresStore
    │   ├── service.go          # regras de negócio
    │   └── service_test.go     # testes unitários com fake store
    └── handler/
        ├── handler.go          # Handler, BindRoutes, mapeamento erro→status
        └── csrf.go             # GET /csrf-token + error handler JSON
```

---

## Como rodar

### Pré-requisitos

- Go 1.22+ (desenvolvido em 1.26)
- Docker e Docker Compose

### 1. Configurar variáveis de ambiente

```bash
cp .env.example .env
```

Preencha o `.env` (valores usados neste projeto):

```dotenv
DB_USER=csrf_user
DB_PASSWORD=csrf_pass
DB_NAME=csrf_db
DB_HOST=localhost
DB_PORT=5433
DB_SSLMODE=disable
CSRF_SECRET=supersecretkey32bytesminimumlen!
APP_ENV=development
PORT=8080
```

> **`CSRF_SECRET` precisa ter exatamente 32 bytes.** O servidor se recusa a subir caso contrário.
> Gere uma chave nova com: `openssl rand -base64 24 | cut -c1-32`

> **Sobre a `DB_PORT`:** ela é a porta **no host**. O padrão do Postgres é `5432`, mas aqui usamos `5433` porque a `5432` já estava ocupada por outro container nesta máquina. Dentro da rede do Compose o Postgres sempre escuta na `5432`. Se a `5432` estiver livre para você, basta trocar `DB_PORT=5432` — o `docker-compose.yml` lê essa variável.

### 2. Subir o banco

```bash
docker compose up -d
```

Aguarde o healthcheck ficar `healthy`:

```bash
docker compose ps
```

### 3. Rodar o servidor

```bash
go mod tidy
go build ./...
go run main.go
```

As migrations rodam automaticamente no boot (são idempotentes — `CREATE TABLE IF NOT EXISTS`):

```
level=INFO msg="conexao com o postgres estabelecida" host=localhost port=5433 database=csrf_db
level=INFO msg="migration aplicada" arquivo=001_create_pessoa_fisica.sql
level=INFO msg="migration aplicada" arquivo=002_create_pessoa_juridica.sql
level=INFO msg="migration aplicada" arquivo=003_create_sessions.sql
level=INFO msg="servidor http escutando" endereco=:8080 ambiente=development
```

Teste rápido:

```bash
curl -s http://localhost:8080/health
# {"status":"ok"}
```

---

## Como obter e usar o token CSRF

O `gorilla/csrf` valida **dois elementos ao mesmo tempo**:

1. o cookie `_gorilla_csrf` (criptografado, contém o token "real");
2. o header `X-CSRF-Token` (contém o token "mascarado").

A requisição só passa se os dois estiverem presentes **e** casarem entre si. Um site atacante consegue até fazer o navegador enviar o cookie, mas **não consegue ler o token** para colocá-lo no header — é aí que a proteção acontece.

### ⚠️ Ponto de atenção com `curl`

Não basta mandar o header: **é obrigatório guardar e reenviar o cookie**. Use `-c` (salvar) e `-b` (enviar):

```bash
# 1) Pega o token E salva o cookie em cookies.txt
TOKEN=$(curl -s -c cookies.txt http://localhost:8080/csrf-token \
  | sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p')

echo "$TOKEN"

# 2) Toda escrita reenvia o cookie (-b) + o header
curl -s -X POST http://localhost:8080/conta \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" \
  -b cookies.txt -c cookies.txt \
  -d '{"tipo":"pf","nome_completo":"Ana Silva","email":"ana@email.com","celular":"11999999999","idade":30,"renda_mensal":5000,"categoria":"premium","saldo_inicial":1000}'
```

Sem o `-b cookies.txt`, a resposta é sempre:

```json
{"error":"token CSRF ausente ou invalido"}
```

> Se você tiver `jq` instalado, o passo 1 fica mais simples:
> `TOKEN=$(curl -s -c cookies.txt http://localhost:8080/csrf-token | jq -r '.csrf_token')`

Métodos seguros (`GET`, `HEAD`, `OPTIONS`, `TRACE`) **não** exigem token.

---

## Documentação dos endpoints

Base: `http://localhost:8080`

Todas as respostas têm `Content-Type: application/json; charset=utf-8`.
Erros seguem o formato `{"error":"mensagem"}`.

Nos exemplos abaixo, assume-se que `$TOKEN` e `cookies.txt` já existem (veja a seção anterior).

---

### `GET /csrf-token`

Emite o token CSRF da sessão atual e envia o cookie `_gorilla_csrf`.

```bash
curl -s -c cookies.txt http://localhost:8080/csrf-token
```

```json
{"csrf_token":"0pYkSk5OfJA7LcVR9PfSTF9gdsB4..."}
```

O token também vai no header de resposta `X-CSRF-Token`.

---

### `GET /health`

Liveness probe.

```bash
curl -s http://localhost:8080/health
```

```json
{"status":"ok"}
```

---

### `POST /conta` — criar conta

Cria uma conta na tabela `pessoa_fisica` ou `pessoa_juridica`, conforme o campo `tipo`.

**Campos comuns:** `tipo`, `idade`, `celular`, `categoria`, `saldo_inicial`
**Só para `pf`:** `nome_completo`, `email`, `renda_mensal`
**Só para `pj`:** `nome_fantasia`, `email_corporativo`, `faturamento`

**Pessoa física:**

```bash
curl -s -X POST http://localhost:8080/conta \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt \
  -d '{"tipo":"pf","nome_completo":"Ana Silva","email":"ana@email.com","celular":"11999999999","idade":30,"renda_mensal":5000,"categoria":"premium","saldo_inicial":1000}'
```

`201 Created`

```json
{"id":1,"tipo":"pf","saldo":1000}
```

**Pessoa jurídica:**

```bash
curl -s -X POST http://localhost:8080/conta \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt \
  -d '{"tipo":"pj","nome_fantasia":"Padaria Central","email_corporativo":"contato@padaria.com","celular":"1133334444","idade":5,"faturamento":250000,"categoria":"empresarial","saldo_inicial":500}'
```

`201 Created`

```json
{"id":1,"tipo":"pj","saldo":500}
```

> Repare: **os dois têm `id = 1`**. Cada tabela tem seu próprio `BIGSERIAL`. Por isso toda requisição que referencia uma conta precisa informar também o `tipo` — a chave lógica é o par `(id, tipo)`.

---

### `GET /conta/{id}/saldo?tipo=pf` — consultar saldo

Método seguro: **não** exige token CSRF. O `tipo` vai na query string (GET não tem corpo).

```bash
curl -s "http://localhost:8080/conta/1/saldo?tipo=pf"
```

`200 OK`

```json
{"id":1,"tipo":"pf","saldo":1000}
```

---

### `POST /conta/{id}/deposito` — depositar

Regra: `amount` deve ser **> 0**.

```bash
curl -s -X POST http://localhost:8080/conta/1/deposito \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt \
  -d '{"tipo":"pf","amount":500}'
```

`200 OK`

```json
{"id":1,"tipo":"pf","saldo":1500}
```

---

### `POST /conta/{id}/saque` — sacar

Regras: `amount` **> 0** e `saldo >= amount`.

```bash
curl -s -X POST http://localhost:8080/conta/1/saque \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt \
  -d '{"tipo":"pf","amount":200}'
```

`200 OK`

```json
{"id":1,"tipo":"pf","saldo":1300}
```

Saldo insuficiente → `422 Unprocessable Entity`:

```json
{"error":"saldo insuficiente"}
```

---

### `POST /conta/transferencia` — transferir

Move valor entre duas contas, **inclusive entre tabelas diferentes**. Executada como transação atômica com `SELECT ... FOR UPDATE` nas duas linhas.

Regras: `amount` **> 0**, origem com saldo suficiente, origem ≠ destino.

```bash
curl -s -X POST http://localhost:8080/conta/transferencia \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt \
  -d '{"from_id":1,"from_tipo":"pf","to_id":1,"to_tipo":"pj","amount":100}'
```

`200 OK` — devolve os dois saldos já atualizados:

```json
{
  "from": {"id":1,"tipo":"pf","saldo":1200},
  "to":   {"id":1,"tipo":"pj","saldo":600},
  "amount": 100
}
```

Se qualquer etapa falhar (destino inexistente, saldo insuficiente), há **rollback** e nenhum saldo muda.

---

### `DELETE /conta/{id}` — encerrar conta

O `tipo` pode vir no corpo JSON **ou** na query string.

```bash
# via corpo
curl -s -X DELETE http://localhost:8080/conta/1 \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt \
  -d '{"tipo":"pf"}'

# via query string
curl -s -X DELETE "http://localhost:8080/conta/1?tipo=pf" \
  -H "X-CSRF-Token: $TOKEN" -b cookies.txt
```

`200 OK`

```json
{"id":1,"tipo":"pf","message":"conta encerrada com sucesso"}
```

---

### Testando a rejeição CSRF

`POST` sem token → `403 Forbidden`:

```bash
curl -s -i -X POST http://localhost:8080/conta/1/deposito \
  -H "Content-Type: application/json" \
  -d '{"tipo":"pf","amount":100}'
```

```
HTTP/1.1 403 Forbidden
Content-Type: application/json; charset=utf-8

{"error":"token CSRF ausente ou invalido"}
```

O mesmo acontece se você mandar o header mas **esquecer o cookie** — prova de que a validação é o par cookie + header.

---

## Estrutura das tabelas

### `pessoa_fisica`

| Coluna | Tipo | Restrições |
|---|---|---|
| `id` | `BIGSERIAL` | `PRIMARY KEY` |
| `renda_mensal` | `DECIMAL(12,2)` | `NOT NULL DEFAULT 0` |
| `idade` | `INTEGER` | `NOT NULL` |
| `nome_completo` | `VARCHAR(255)` | `NOT NULL` |
| `celular` | `VARCHAR(20)` | `NOT NULL` |
| `email` | `VARCHAR(255)` | `NOT NULL UNIQUE` |
| `categoria` | `VARCHAR(50)` | `NOT NULL` |
| `saldo` | `DECIMAL(12,2)` | `NOT NULL DEFAULT 0` |

### `pessoa_juridica`

| Coluna | Tipo | Restrições |
|---|---|---|
| `id` | `BIGSERIAL` | `PRIMARY KEY` |
| `faturamento` | `DECIMAL(15,2)` | `NOT NULL DEFAULT 0` |
| `idade` | `INTEGER` | `NOT NULL` |
| `nome_fantasia` | `VARCHAR(255)` | `NOT NULL` |
| `celular` | `VARCHAR(20)` | `NOT NULL` |
| `email_corporativo` | `VARCHAR(255)` | `NOT NULL UNIQUE` |
| `categoria` | `VARCHAR(50)` | `NOT NULL` |
| `saldo` | `DECIMAL(12,2)` | `NOT NULL DEFAULT 0` |

### `sessions` (usada pelo `alexedwards/scs`)

| Coluna | Tipo | Restrições |
|---|---|---|
| `token` | `TEXT` | `PRIMARY KEY` |
| `data` | `BYTEA` | `NOT NULL` |
| `expiry` | `TIMESTAMPTZ` | `NOT NULL` (índice `sessions_expiry_idx`) |

Inspecionar o banco:

```bash
docker exec -it csrf_postgres psql -U csrf_user -d csrf_db -c "\dt"
docker exec -it csrf_postgres psql -U csrf_user -d csrf_db -c "SELECT id, nome_completo, saldo FROM pessoa_fisica;"
```

---

## Códigos de status

| Código | Quando |
|---|---|
| `200 OK` | Operação concluída |
| `201 Created` | Conta criada |
| `400 Bad Request` | JSON inválido, campo faltando, `tipo` inválido, valor ≤ 0, origem = destino |
| `403 Forbidden` | Token CSRF ausente ou inválido |
| `404 Not Found` | Conta (ou rota) não encontrada |
| `405 Method Not Allowed` | Método não suportado na rota |
| `409 Conflict` | E-mail já cadastrado (viola `UNIQUE`) |
| `422 Unprocessable Entity` | Saldo insuficiente |
| `500 Internal Server Error` | Erro inesperado (detalhe vai só para o log) |

---

## Testes

### Testes unitários

Cobrem as regras de negócio com um fake `Store` em memória — não precisam de banco nem Docker:

```bash
go test ./... -v
```

```
ok  github.com/msixel/servidor-csrf/internal/account
```

### Fluxo completo com curl

```bash
# 0) token + cookie
TOKEN=$(curl -s -c cookies.txt http://localhost:8080/csrf-token \
  | sed -n 's/.*"csrf_token":"\([^"]*\)".*/\1/p')

AUTH=(-H "Content-Type: application/json" -H "X-CSRF-Token: $TOKEN" -b cookies.txt)

# 1) cria PF (id=1) e PJ (id=1)
curl -s -X POST http://localhost:8080/conta "${AUTH[@]}" \
  -d '{"tipo":"pf","nome_completo":"Ana Silva","email":"ana@email.com","celular":"11999999999","idade":30,"renda_mensal":5000,"categoria":"premium","saldo_inicial":1000}'

curl -s -X POST http://localhost:8080/conta "${AUTH[@]}" \
  -d '{"tipo":"pj","nome_fantasia":"Padaria Central","email_corporativo":"contato@padaria.com","celular":"1133334444","idade":5,"faturamento":250000,"categoria":"empresarial","saldo_inicial":500}'

# 2) saldo
curl -s "http://localhost:8080/conta/1/saldo?tipo=pf"           # 1000

# 3) depósito e saque
curl -s -X POST http://localhost:8080/conta/1/deposito "${AUTH[@]}" -d '{"tipo":"pf","amount":500}'  # 1500
curl -s -X POST http://localhost:8080/conta/1/saque    "${AUTH[@]}" -d '{"tipo":"pf","amount":200}'  # 1300

# 4) transferência PF -> PJ
curl -s -X POST http://localhost:8080/conta/transferencia "${AUTH[@]}" \
  -d '{"from_id":1,"from_tipo":"pf","to_id":1,"to_tipo":"pj","amount":100}'

# 5) regras de negócio
curl -s -X POST http://localhost:8080/conta/1/saque    "${AUTH[@]}" -d '{"tipo":"pf","amount":999999}'  # 422
curl -s -X POST http://localhost:8080/conta/1/deposito "${AUTH[@]}" -d '{"tipo":"pf","amount":-50}'     # 400
curl -s "http://localhost:8080/conta/99999/saldo?tipo=pf"                                               # 404

# 6) rejeição CSRF (sem token) -> 403
curl -s -X POST http://localhost:8080/conta/1/deposito \
  -H "Content-Type: application/json" -d '{"tipo":"pf","amount":100}'

# 7) encerrar conta
curl -s -X DELETE http://localhost:8080/conta/1 "${AUTH[@]}" -d '{"tipo":"pf"}'
```

---

## Encerrando

```bash
docker compose down          # para o banco (mantém os dados no volume)
docker compose down -v       # para o banco e apaga o volume
```
