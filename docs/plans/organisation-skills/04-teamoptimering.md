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

## Uppföljning: rekryteringskommandots hjälpflaggor

I körningen för del 3 tolkades `neil recruit --help` som en uppgift och startade en extra agent. `neil recruit --help` och `neil recruit -h` ska visa hjälp utan att köa en rekrytering. Okända flaggor ska ge ett tydligt fel i stället för att tolkas som uppgifter. Lägg till CLI-tester som verifierar att inget av fallen skriver en rekryteringsbegäran och att `--status` fortsätter fungera.

## Uppföljning: kan vi förklara och utvärdera teamstorleken?

Del 3 startade med två agenter och ett tak på tio. Två rekryteringar gav totalt fyra agenter, men en av dem utlöstes av `--help`. Fyra var alltså ett utfall, inte ett dokumenterat beslut om optimal teamstorlek.

- Följ om det fanns konkret, obemannat arbete som kunde startas direkt när teamet hade ledig kapacitet. Skilj det från arbete som väntade på ett gränssnitt, riskerade filkonflikter eller redan hade en ansvarig.
- Gör det möjligt att i efterhand se varför en rekrytering gjordes eller varför teamet inte växte trots ledig kapacitet, utan att införa ett fast måltal för antal agenter.
- Jämför upprepade körningar av samma uppgift med olika tak, exempelvis 4 och 7, med samma startteam, modell och acceptanstester. Mät väggtid, tokens/kostnad, väntetid för review och omarbete; räkna inte ett högre agentantal som en vinst i sig.

## Separat uppföljning: överflödiga auto-reviewers

I körning `neil-1582029466` auto-rekryterades agent 5–8 för R1–R4. Agent 5 och 6 lämnade en review var trots att en annan agent redan hade godkänt samma head; agent 6 hittade ett konkret problem. För R3 och R4 hann andra agenter godkänna och merga innan den dedikerade reviewern avslutade sin tur utan egen review. Tidslinjen gjorde inte den skillnaden tydlig.

- Undersök när Neil bör ge befintliga agenter företräde, och kontrollera att uppdraget fortfarande är relevant innan en dedikerad reviewer startar. Utvärdera om pågående granskning av ett redan mergat eller ersatt head kan avslutas utan att förlora värdefull extra granskning av en ännu öppen ändring.
- Gör det synligt i dashboarden att agenten är en dedikerad reviewer, vilken request den fick, och om den lämnade en review eller om uppdraget redan var löst när turen avslutades.
- Täck kapplöpningen med ett schemaläggartest: en befintlig agent granskar medan en dedikerad reviewer köas eller arbetar. Mät onödiga turer och kostnad utan att sänka reviewkvaliteten.
