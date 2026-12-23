# Del 4 – Adaptiv teamstorlek och duplicate claims

## Syfte

Självrekrytering ska vara effektiv utan att teamet växer med dubbelarbete.

## Leverabler

- Normalisera claim- och rekryteringstexter.
- Upptäck nära dubbletter mot aktiva claims och köade rekryteringar.
- Avvisa överlappande `neil recruit` med tydlig anledning.
- Föreslå retire för en agent som saknar unikt arbete.
- Visa ledig kapacitet, dubbletter och rekommendation i `neil recruit --status`.

## Beroenden

- Del 1: events och skillruntime.

## Acceptanskriterier

- Dubbletter stoppas med förklaring, utan att blockera annat arbete.
- Jämlika agenter, claim-TTL och befintlig concurrent-limit bevaras.
- En agent som redan arbetar med ett område blir inte avstängd av misstag.

## Test

- Enhetstester för normalisering och likhetsdetektion.
- Integrationstest med två agenter som försöker claima samma område.
- Test att olika områden med liknande ord inte felaktigt klassas som dubblett.
