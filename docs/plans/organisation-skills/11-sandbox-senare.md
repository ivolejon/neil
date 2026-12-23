# Parkerat till senare – Opt-in sandbox och nätverkspolicy

Denna del ingår inte i den aktuella planen.

## Varför parkerad

Sandbox och nätverkskontroll är säkerhetskritiska och kräver separat verifiering per plattform. Neil ska fortsätta köra vanliga lokala checkouts som standard och inte få Docker som standardberoende.

## Möjlig framtida inriktning

- `sandbox.mode: "off"` som standard.
- Opt-in plattformsprofil, till exempel OS-sandbox där det finns.
- Container endast som uttryckligt val.
- Valfri nätverksallowlist med loggning av blockerade försök.
- Dokumentera att det är en säkerhetsgräns först när den är verifierad.

## När det blir aktuellt

- Del 8 (persistens) bör vara klar för reproducerbara run-kataloger.
- Säkerhetsmodellen ska granskas separat innan något aktiveras som standard.
