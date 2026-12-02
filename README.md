# HSP-Dreame

Dreame-Saugroboter-Plugin für HomeSphere. Es steuert einen Dreame-Saugroboter **lokal** über das miIO-Protokoll (UDP, Port 54321) und
die MIoT-Eigenschaften und -Aktionen des Modells: Zustand, Akku, Start, Pause, Stopp, Rückkehr zur Station, Orten, Saugstufe,
Wassermenge, Verbrauchsteile und Zähler für Dashboards und Automationen. Plugin-ID: `dreame`. Das Plugin meldet sich bei **keiner Cloud**
an (weder Xiaomi noch Dreame); es braucht nur die IP-Adresse und den Geräte-Token.

> **Ungetestet am echten Gerät.** Die Tests laufen ausschließlich gegen Fakes auf Loopback (siehe unten). Die Zuordnung der
> MIoT-Adressen stammt aus den öffentlichen MIoT-Spezifikationen der Modelle (miot-spec.org) und der Dokumentation der
> Home-Assistant-Integration [Tasshack/dreame-vacuum](https://github.com/Tasshack/dreame-vacuum); der eigene Code ist neu geschrieben.
> Rückmeldungen von echten Geräten sind willkommen.

## Was es kann

Ein Gerät je Saugroboter, Kennung = miIO-Geräte-ID (bleibt auch bei neuer IP-Adresse gleich). Welche Funktionen ein Gerät hat, entscheidet die
Modelltabelle (nächster Abschnitt); nur Funktionen, die das Modell laut Tabelle hat, werden angelegt.

| In HomeSphere | Art | Herkunft (siid/piid) |
|---|---|---|
| **Saugroboter** (Start, Stopp, Pause, Zur Station) | `vacuum` | Zustand 2/1; Aktionen 2/1 Start, 2/2 Pause, 4/2 Stopp, 3/1 Zur Station |
| **Orten** | Taste | Aktion 7/1 (Roboter sagt „Hier bin ich“) |
| **Zustand** | Sensor mit Klartext (de/en) | 2/1 |
| **Fehler** | Sensor mit Klartext (de/en), Rohcode im Zustand (`code`) | 2/2 |
| **Akku** | Sensor in % (Anzeige als Batterie) | 3/1 |
| **Lädt** | Binärsensor | 3/2 |
| **Saugstufe** | Auswahl: Leise, Standard, Stark, Turbo | 4/4 (bei kleinen Modellen 2/3) |
| **Wassermenge** | Auswahl: Niedrig, Mittel, Hoch | 4/5, nur Modelle mit Wassertank **ohne** gepackten Reinigungsmodus |
| **Reinigungsdauer** (min), **Gereinigte Fläche** (m²) | Sensoren | 4/2, 4/3 |
| **Hauptbürste, Seitenbürste, Filter, Wischpad, Sensoren reinigen** (Rest in %) | Sensoren | 9/2, 10/2, 11/1, 18/1, 16/1 |
| dazu je **Restzeit in Stunden** | Sensoren (Diagnose) | 9/1, 10/1, 11/2, 18/2, 16/2 |
| **Reinigungen gesamt**, **Fläche gesamt** (m²), **Reinigungszeit gesamt** (min) | Sensoren, nur steigend (`state_class: total_increasing`) | 12/3, 12/4, 12/2 |
| **Nicht stören** | Schalter (an/aus; die Zeiten bleiben unverändert) | 5/1 |
| **Modell**, **Firmware-Version** | Sensoren (Diagnose) | `miIO.info` |
| **Reinigungsmodus (Rohwert)**, **Wassermenge (Rohwert)** | Sensoren (Diagnose), nur Modelle mit gepacktem Reinigungsmodus | 4/23, 4/5 |

Der Zustand des Roboters (`state` im `vacuum`, Wert des Sensors „Zustand“) ist ein stabiler englischer Bezeichner, nicht die Zahl und
nicht der Text in Systemsprache: `sweeping`, `idle`, `paused`, `error`, `returning`, `charging`, `mopping`, `drying`, `washing`,
`returning_to_wash`, `building`, `sweeping_and_mopping`, `charging_completed`, `upgrading`, … (38 Werte; ein unbekannter Wert heißt
`unknown`). Die rohe Zahl steht daneben im Zustand (`code`). Automationen vergleichen mit dem Bezeichner; der Klartext (Deutsch/Englisch,
nach Systemsprache) kommt über `value_labels` und ändert eine Automation nie. Beim Fehler ist der Wert die Fehlernummer als Text (`"0"` =
kein Fehler); die Beschriftungen kennen rund 130 Fehlercodes.

Nach einem Befehl fragt das Plugin sofort und noch einmal nach zwei Sekunden ab. Auswahl und Schalter melden den neuen Wert sofort, die
nächste Abfrage korrigiert ihn, falls das Gerät etwas anderes meldet.

## Unterstützte Modelle

Das Plugin erkennt das Modell über `miIO.info` und wählt danach die Zuordnung. **Kein Modell wurde an einem echten Gerät ausprobiert**:
Die Zuordnung je Modell ist aus der öffentlichen MIoT-Spezifikation des Modells abgeleitet (Status „Spezifikation“), die Tests laufen nur
gegen Fakes. Ein Modell, das nicht in der Tabelle steht, bekommt das **generische Profil** (Status „generisch“): Zustand, Fehler, Akku,
Lädt, Saugstufe, Reinigungsdauer und -fläche, Start, Pause, Stopp, Zur Station, Orten, Modell und Firmware, ohne Verbrauchsteile, Zähler,
Wassermenge und Nicht stören. Fragt ein Gerät eine Eigenschaft nicht, steht die Funktion „nicht verfügbar“ (Grund `no_value`).

Modelle tragen den Präfix `dreame.vacuum.`; hier ohne ihn:

| Modelle (Status: Spezifikation) | Funktionen |
|---|---|
| `p2008` `p2009` `p2028` `p2028a` `p2029` `p2041` `p2041o` `p2140` `p2140a` `p2140o` `p2140p` `p2140q` `p2148o` `p2150a` `p2150b` `p2150o` `p2156o` `p2259` `r2205` `r2209` | alles außer Wischpad-/Sensor-Verbrauch: Saugstufe, Wassermenge, Nicht stören, Bürsten/Filter, Zähler |
| `p2036` `p2157` `p2187` | wie oben |
| `p2114a` `p2114o` `r2211o` | wie oben, zusätzlich Verbrauch Wischpad |
| `p2149o` | wie oben, aber gepackter Reinigungsmodus (Wassermenge nur als Rohwert) |
| `p2027` `r2104` `r2210` `r2228` `r2254` | gepackter Reinigungsmodus, zusätzlich Wischpad |
| `r2216o` | gepackter Reinigungsmodus, zusätzlich Sensoren reinigen |
| `r2215` `r2228o` `r2228z` `r2232a` `r2232c` `r2233` `r2235` `r2246` `r2247` `r2251o` | gepackter Reinigungsmodus, zusätzlich Wischpad und Sensoren reinigen |
| `p2156` | kleinste Spezifikation: Zustand, Fehler, Akku, Lädt, Saugstufe (2/3), Pause und Stopp (dieselbe Aktion 2/2), Zur Station; kein Orten |
| `ma1808` `mb1808` `mc1808` `md1808` (Erste Generation, „1C“) | eigene Anordnung der Dienste (Zustand 3/2, Akku 2/1, Saugstufe 18/6, Nicht stören 20/1, Bürsten/Filter 26/27/28, Zähler 18/13–15, Orten 17/1); Pause und Stopp sind dieselbe Aktion 3/2; keine Reinigungsdauer, keine Wassermenge |
| alle anderen | generisch (siehe oben) |

Die Modelle der Tabelle sind die mit freigegebener MIoT-Spezifikation (48 Stück); Funktionsgruppen sind dort gesetzt, wo die Spezifikation
die Eigenschaft an der Adresse führt, die das Plugin liest. Annahmen, die **nicht** aus der Spezifikation stammen: die Einheiten (Stunden,
%, Minuten, m²) der Verbrauchs- und Gesamtwerte entsprechen der Home-Assistant-Integration; die Bedeutung von Pause und Stopp bei den kleinen
Modellen (eine Aktion für beides) ist eine Annahme; die Wertelisten für Saugstufe (0–3) und Wassermenge (1–3) stammen aus der Integration.

**Gepackter Reinigungsmodus:** Bei Modellen mit Wischstation liegen Reinigungsmodus, Stationsreinigung und Wassermenge in *einer* Zahl
(4/23); die Home-Assistant-Integration setzt sie je nach Fähigkeiten des Modells unterschiedlich zusammen. Weil das Plugin diese
Fähigkeiten nicht sicher kennt, schreibt es dort nichts und zeigt nur die Rohwerte als Diagnose-Sensoren. Saugstufe, Start, Stopp und
die übrigen Funktionen bleiben nutzbar.

## Einrichtung

### Token beschaffen

miIO verschlüsselt jede Nachricht mit dem **Geräte-Token** (32 Hexzeichen). Das Plugin meldet sich bei keiner Cloud an; den Token muss man
selbst beschaffen:

- Ist der Roboter in der App **Xiaomi Home / Mi Home** eingebunden, liest das Werkzeug
  [Xiaomi-cloud-tokens-extractor](https://github.com/PiotrMachowski/Xiaomi-cloud-tokens-extractor) die Token der Geräte des eigenen Kontos
  aus (es meldet sich mit dem eigenen Xiaomi-Konto an: das Werkzeug läuft auf dem eigenen Rechner, nicht im Plugin).
- Ist der Roboter nur in der **Dreamehome**-App eingebunden, zeigt die App den Token nicht an. Die Dokumentation der Home-Assistant-Integration
  [Tasshack/dreame-vacuum](https://github.com/Tasshack/dreame-vacuum) beschreibt den Weg für den lokalen Betrieb; die Ergebnisse hängen
  vom Modell und der Firmware ab und wurden für dieses Plugin nicht geprüft.
- Der Token ändert sich, wenn man den Roboter neu mit WLAN koppelt (Reset der Verbindung). Dann den neuen Token eintragen.
- Liefert ein Werkzeug einen Token mit **96** Zeichen, ist er noch verschlüsselt; das Plugin braucht die entschlüsselte Fassung mit 32 Zeichen.

Der Token ist ein Geheimnis: wer ihn kennt und im selben Netz sitzt, steuert den Roboter. Der Kern versiegelt das Feld; das Plugin gibt es
nirgends aus.

### Konfigurieren

Dem Roboter eine feste IP-Adresse geben (DHCP-Reservierung im Router), dann in der Verwaltung unter **Plugins → Dreame Saugroboter**:

- `name`: Anzeigename des Geräts (optional, Standard „Dreame“),
- `host`: IPv4-Adresse oder Hostname des Roboters (ohne Port, ohne `http://`),
- `token`: der Geräte-Token, 32 Hexzeichen (Feld mit Passwortschutz),
- `poll_seconds`: Abfrageintervall in Sekunden, 5–3600, Standard 15.

Das Plugin braucht die Konfiguration eines **einzelnen** Roboters: der Kern versiegelt geheime Felder nur auf oberster Ebene der
Konfiguration, nicht in Listen von Objekten. Für mehrere Roboter ist das ein Kern-Thema (siehe Grenzen).

Beim Start meldet sich das Plugin sofort bereit; die erste Verbindung (Handshake, `miIO.info`) läuft im Hintergrund. Das Gerät erscheint in
HomeSphere, sobald der Roboter geantwortet hat. Die Plugin-Aktionen (nur Administratoren) sind `status` (verbunden, Geräte-ID, Modell,
ob die Modelltabelle greift, letzter Fehler, letzte erfolgreiche Abfrage; ohne Adresse und Token) und `refresh` (sofort abfragen).

### Netzwerk und Docker

miIO läuft über UDP zur IP-Adresse des Roboters. In einem Docker-Container reicht das normale Bridge-Netz: der Container sendet an den Roboter,
die Antwort findet über das Connection-Tracking des Hosts zurück, **Host-Netzwerk ist nicht nötig**. Voraussetzung ist, dass die IP des
Roboters aus dem Container erreichbar ist; Firewalls und VLANs müssen UDP 54321 vom Kern zum Roboter und die Antworten zurück erlauben.

### Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-Dreame` eintragen. HomeSphere lädt das Paket des neuesten Releases für die eigene
Plattform (linux/amd64, linux/arm64 oder darwin/arm64 für die Entwicklung auf dem Mac), installiert es deaktiviert und sucht danach alle
6 Stunden nach neuen Releases. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Verhalten bei Fehlern

- Jede Netzwerkoperation hat eine Frist: ein Versuch dauert höchstens 2 Sekunden, ein Aufruf wird bis zu dreimal versucht (UDP verliert
  Pakete). Nach einem Timeout beginnt der nächste Versuch mit einem neuen Handshake (Stempel und Geräte-ID werden neu abgeglichen).
- Je Roboter läuft **eine** Anfrage zugleich; Befehle warten auf eine laufende Abfrage (höchstens 9 Sekunden, dann Fehler `unavailable`).
- Eine fehlgeschlagene Abfrage lässt die Werte stehen; erst die zweite in Folge macht alle Funktionen „nicht verfügbar“ (Grund
  `no_response`). Pro Zustandswechsel gibt es eine Warnung im Log und eine Meldung, wenn der Roboter wieder antwortet.
- Antwortet unter der Adresse ein anderer Roboter (andere Geräte-ID), werden die Funktionen des alten Geräts „nicht verfügbar“, danach
  wird das neue Gerät angelegt und das alte entfernt.
- Eine Eigenschaft, die der Roboter verweigert (Code ≠ 0), macht nur die zugehörige Funktion „nicht verfügbar“ (Grund `no_value`).

## Grenzen

- **Keine Karte.** Kartendaten (Grundriss, Weg, Sperrzonen) werden weder gelesen noch gezeichnet.
- **Keine Raum-, Zonen- oder Punktreinigung.** Dafür sind Segment-IDs aus der Karte nötig; ohne Karte wären es geratene Zahlen. Das Plugin
  startet die normale Reinigung (Aktion 2/1).
- **Keine Zeitpläne, Kurzbefehle, Sprachpakete, Teppicherkennung, Hindernis-Einstellungen, Stationsfunktionen** (Absaugen, Waschen, Trocknen
  starten) und keine Zurücksetzen-Aktionen für Verbrauchsteile; „Nicht stören“ ist nur ein Schalter.
- **Kein Reinigungsmodus-Schalter** (Saugen/Wischen/beides): bei Modellen mit Wischstation ist er in 4/23 gepackt (siehe oben), bei den
  übrigen Modellen gibt es ihn nicht als eigene Eigenschaft.
- **Ein Roboter je Plugin-Instanz.** Der Kern kann Geheimnisse in Listen von Objekten nicht versiegeln; für mehrere Roboter müsste der Kern das
  können (oder das Plugin mehrfach installierbar sein).
- **Nur lokal.** Roboter ohne lokale miIO-Schnittstelle oder Firmware, die sie sperrt, lassen sich nicht ansprechen; Geräte nur in der
  Cloud ebenso wenig.
- Die Reihenfolge der Auswahl-Optionen ist die Reihenfolge der Stufen (leise bis Turbo).

## Sicherheit

Der Token kommt aus der Konfiguration (versiegelt vom Kern) und wird nur zum Ableiten von Schlüssel und IV (MD5, wie das miIO-Protokoll es
vorschreibt) und für die Prüfsumme verwendet. Er steht in keinem Fehlertext, Log, Zustand, Attribut oder in der Statusantwort; eine
Schutzschicht entfernt ihn zusätzlich aus allem, was ans Log oder an den Kern geht. `miIO.info` wird nur auf Modell, Firmware, Hardware
und MAC-Adresse gelesen (die Antwort enthält mehr, teils auch Zugangsdaten). Antworten mit falscher Prüfsumme werden verworfen.
Hinweis: miIO ist ein altes, schwaches Protokoll (MD5, kein Schutz vor Wiedereinspielung außerhalb des Stempels); der Roboter gehört in ein
vertrauenswürdiges Netz.

## Entwicklung

```bash
make test                                   # go test ./...
make check SMARTHOME=/pfad/zu/smarthome     # baut und lässt den Kern das Paket prüfen (market pack)
make package SMARTHOME=/pfad/zu/smarthome   # dist/dreame-<version>-<os>-<arch>.tar.gz
```

Lokal baut das Plugin gegen das SDK in einem Checkout von HomeSphere. Dafür eine `go.work` anlegen (sie ist nicht im Repo):

```
go 1.27

use .

replace github.com/Code-Sphere-Development/HomeSphere/sdk/go => /pfad/zu/HomeSphere/sdk/go
```

Die Tests laufen gegen ein Fake-Gerät auf Loopback (`127.0.0.1`, UDP) und nie gegen einen echten Roboter oder eine Cloud. Sie prüfen unter
anderem Paketaufbau und Entschlüsselung gegen einen unabhängig (Python `hashlib` und `openssl`) berechneten Vektor, Handshake und Stempel,
Zuordnung der Antworten über die Anfrage-ID, Wiederholungen, die JSON-Formen von `get_properties`, `set_properties` und `action`, die
Modelltabelle samt Rückfall, die Zuordnung der Befehle zu siid/aiid, die Beschriftungen und dass der Token nirgends auftaucht.

Die Modelltabelle (`models.go`) entstand aus den veröffentlichten MIoT-Spezifikationen: je Modell die Dienste und Eigenschaften der
Spezifikation gegen die Adressen, die das Plugin liest.

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen (`git tag v0.1.0 && git push origin v0.1.0`).
3. Der Workflow `.github/workflows/release.yml` prüft, dass der Tag zur Version passt, baut den Kern (für `market pack`) aus dem
   öffentlichen HomeSphere-Repo, testet, paketiert für linux/amd64, linux/arm64 und darwin/arm64 und legt das GitHub-Release mit den
   Paketen an. Der Release baut gegen das SDK auf `main` von HomeSphere, nicht gegen den in `go.mod` festgehaltenen Stand.
4. HomeSphere erkennt das neue Release beim nächsten Abgleich; aktualisiert wird auf Klick.
