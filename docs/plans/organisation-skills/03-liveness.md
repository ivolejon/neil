# Del 3 – Liveness och progress

## Syfte

Hålla igång långa teamkörningar och göra det lättare att upptäcka fastnade eller tysta agenter.

## Leverabler

- **deadline** – påminnelse på boarden före run-slut.
- **publish_nudge** – påminnelse efter en tur som saknar boardanteckning.
- **idle_watchdog** – upptäcker en idle agent medan arbete finns kvar.
- **silence_watchdog** – reagerar om en agent varit tyst för länge under en tur.
- **progress_digest** – periodisk sammanfattning av claims, merges, aktiva agenter och risker.

## Skydd mot spam

- Cooldown per agent och skill.
- Max antal åtgärder per agent och körning.
- Alla åtgärder syns i dashboarden och på boarden.
- Skillen kan stängas av per körning.

## Beroenden

- Del 1: events och skillruntime.

## Acceptanskriterier

- Inga oändliga nudge-loopar.
- En tyst/idle agent får en förståelig påminnelse med orsak.
- Progress digest ändrar inte körningens state.
- Vanliga agenter behåller samma arbetsflöde och rättigheter.

## Test

- Enhetstester för cooldown och tröskelvärden.
- Integrationstest med långsam fake-adapter och tyst agent.
- Test att avstängd skill inte skickar några actions.
