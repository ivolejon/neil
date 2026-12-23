# Del 5 – Wake-ramp och backoff

## Syfte

Undvika att många agenter slår mot modell-API:t samtidigt och hantera rate limits bättre.

## Leverabler

- Progressiv startfördröjning när antalet agenter överstiger en konfigurerbar tröskel.
- Backoff vid rate limit/429 eller upprepade adapterfel.
- Konfiguration:
  ```json
  "wake": {
    "maxStaggerSeconds": 120,
    "rampAgentThreshold": 16,
    "backoffSeconds": 15
  }
  ```
- Rampen påverkar endast startordning, inte rättigheter eller merge-regler.

## Beroenden

- Del 1: events och config.

## Acceptanskriterier

- Små team påverkas inte.
- Stora team får en mätbar utspridning.
- Backoff kan avbrytas av run timeout och context cancellation.
- Ingen agent tappas eller dubbelstartas.

## Test

- Enhetstester för rampberäkning.
- Integrationstest med många fake-agenter och simulerad 429/backoff.
