# Del 10 – Valfritt MCP-gränssnitt

## Status (completion note)

Implementerat: `neil mcp` är en opt-in stdio-server med newline-delimited JSON-RPC 2.0 (`initialize`, `tools/list`, `tools/call`, `ping`). Tools täcker board (read/write/grep/unfold), meddelanden (send/inbox/ack), claim, recruit/recruit_status och retire; alla anropar samma `internal/cli`-väg som agent-CLI:t. Inga fil-, shell- eller patchverktyg exponeras, `board_write` tar bara inline text och argument valideras mot JSON-schema. MCP startas bara när kommandot körs och påverkar inte vanligt CLI-flöde; stängning av processen stänger av det.

## Syfte

Andra harnessar kan föredra tool-anrop framför shell-CLI. MCP ska vara en tunn adapter, inte en ny kärna.

## Leverabler

- `neil mcp` över stdio.
- Tools för board: read, write, grep, unfold.
- Tools för messages, recruit och retire.
- Samma validering, identitet och audit-logg som CLI:t.
- CLI är fortsatt canonical.

## Beroenden

- Del 1: events och actionvalidering.

## Acceptanskriterier

- En MCP-klient kan läsa/skriva board och skicka meddelanden med samma regler som CLI:t.
- Otillåtna identiteter och recipients avvisas.
- Inga hemligheter eller godtyckliga filer exponeras.
- MCP kan stängas av och påverkar inte CLI-flödet.

## Test

- Enhetstester för tool-scheman och validering.
- Integrationstest med en stdio-MCP-klient.
- Regressionstest att CLI-beteendet är oförändrat.
