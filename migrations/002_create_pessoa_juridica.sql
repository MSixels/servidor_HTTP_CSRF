CREATE TABLE IF NOT EXISTS pessoa_juridica (
    id                BIGSERIAL PRIMARY KEY,
    faturamento       DECIMAL(15,2) NOT NULL DEFAULT 0,
    idade             INTEGER NOT NULL,
    nome_fantasia     VARCHAR(255) NOT NULL,
    celular           VARCHAR(20) NOT NULL,
    email_corporativo VARCHAR(255) NOT NULL UNIQUE,
    categoria         VARCHAR(50) NOT NULL,
    saldo             DECIMAL(12,2) NOT NULL DEFAULT 0
);
