package broker

import "ai-trade/internal/exchange"

// Broker is the execution abstraction used by the daemon.
// Strategies never call this directly — they emit signals; the daemon routes via Broker.
type Broker interface {
	exchange.OrderRouter
	Mode() Mode
}
