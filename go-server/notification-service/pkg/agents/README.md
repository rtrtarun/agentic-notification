# agents

The agent registry (milestone 50b). It lists the agents that report to a workspace.

The registry is only descriptive. Ingestion does not read it. The service handles the event of an unregistered agent or a retired agent as it handles each other event. A registration does not give or remove access.

- **Discovered agents** come from the `agentName` of the stored events. `event.AgentReader` reads them: the last time of each agent, and the steps, failed steps and worst attention class of the last 24 hours.
- **Registered agents** have a display name, an owner, a team, a description and a status (`active` or `retired`).
- `Service.List` and `Service.Get` join the two on the exact name. Letter case is important.
- `Service.Register` changes only the fields that are not nil. A name in a registration has 1 to 100 ASCII letters, digits, `.`, `_` or `-`, with a letter or digit first (`namePattern`). `/api/events` accepts more names. Such an agent stays in the list, but it cannot be registered. A description has a maximum of 500 characters. The other fields have a maximum of 100.
- `Service.Delete` removes the registration. The events stay, so the agent stays in the list as a discovered agent.

## Storage

`Store` has a `MemoryStore` and a `PostgresStore` (table `agents`, primary key `tenant_id, name`). Each method takes the tenant. One contract (`store_contract_test.go`) runs on the two stores. The console uses tenant `default` only.
