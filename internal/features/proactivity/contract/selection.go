package contract

func PublicPacketSources(p Packet) []PublicSource {
	var out []PublicSource
	if p.Research != nil {
		for _, topic := range p.Research.Topics {
			out = append(out, topic.Sources...)
		}
	}
	return out
}

type PreparedSelection struct {
	Packet    Packet
	Proposal  Proposal
	Selection Selection
	Selected  []Opportunity
	Public    []PublicSource
	Bad       PublicChanges
}

type DeliveryPlan struct {
	State, Key string
	Public     []PublicSource
	Connectors []ConnectorSource
}
