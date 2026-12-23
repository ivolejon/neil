# Del 7 – Valfria specialistagenter

## Syfte

Möjliggöra oberoende testning och liknande specialistuppgifter utan att tvinga roller på det vanliga teamet.

## Leverabler

- En valfri **tester**-skill som startar separata testagenter och en eventuell judge.
- Egen prompt, egen checkout/testkatalog och egen turn-budget.
- Testartefakt och resultatrapportering via board/meddelanden.
- Separat `skillAgents`-tak som inte räknas mot teamets `maxAgents`.
- Vanliga teamagenter förblir jämlika.

## Konfiguration (förslag)

```json
{
  "skills": [
    { "name": "tester", "everySeconds": 1800, "writers": 1 }
  ]
}
```

## Beroenden

- Del 1: skillruntime och actions.
- Del 2: budget för testagenternas usage.
- Del 3: liveness för långa testpass.
- Del 6: hooks/actionmodell.

## Acceptanskriterier

- Teamet kan köra helt utan specialistagenter.
- Med tester-skillen påverkas inte teamets `maxAgents`.
- Testagenter kan inte ändra teamets checkouts eller merged main utanför tillåtna actions.
- Resultatet från testagenterna syns i dashboarden och på boarden.

## Test

- Integrationstest med fake testagent som publicerar en testsvit.
- Test att `skillAgents`-taket respekteras.
- Test att tester-skillen kan stängas av och att körningen då är oförändrad.
