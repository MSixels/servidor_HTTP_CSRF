package account

import "math"

// round2 arredonda para 2 casas decimais, casando com DECIMAL(12,2) do schema.
//
// O desafio especifica float64 nos DTOs, e float64 nao representa exatamente
// valores como 0.1. Sem arredondamento, uma sequencia de operacoes acumula
// erro: dez depositos de 0.10 somam 0.9999999999999999, e 0.3 - 0.1 resulta
// em 0.19999999999999998. O valor persistido passa entao a divergir do
// exibido. Normalizar na fronteira do banco mantem o saldo coerente.
// A solucao definitiva e trabalhar com centavos (int64) ou pgtype.Numeric
// -- ver "Melhorias futuras" no RELATORIO.md.
func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
