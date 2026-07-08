CREATE TABLE IF NOT EXISTS pessoa_fisica (
    id            BIGSERIAL PRIMARY KEY,
    renda_mensal  DECIMAL(12,2) NOT NULL DEFAULT 0,
    idade         INTEGER NOT NULL,
    nome_completo VARCHAR(255) NOT NULL,
    celular       VARCHAR(20) NOT NULL,
    email         VARCHAR(255) NOT NULL UNIQUE,
    categoria     VARCHAR(50) NOT NULL,
    saldo         DECIMAL(12,2) NOT NULL DEFAULT 0
);
