# HSP-Dreame

Dreame-Saugroboter-Plugin für HomeSphere. Es steuert Dreame-Saugroboter **lokal** über das miIO-Protokoll (UDP, Port 54321) oder, wenn
der Roboter in der **Dreame-App** (Dreamehome-Konto) eingerichtet ist, über die **Dreame-Cloud**, jeweils mit denselben
MIoT-Eigenschaften und -Aktionen des Modells: Zustand, Akku, Start, Pause, Stopp, Rückkehr zur Station, Orten, Saugstufe,
Wassermenge, Verbrauchsteile und Zähler für Dashboards und Automationen. Plugin-ID: `dreame`. Hinzugefügt werden die Roboter über
„Gerät hinzufügen“: per **Suche im Netzwerk**, über das **Dreame-App-Konto (Dreamehome)** oder über das **Mi-Home-Konto** (einmalige
Anmeldung, um IP-Adresse und Token für den lokalen Betrieb zu lesen). Das Passwort wird nie gespeichert. Nur der Dreamehome-Weg braucht im
laufenden Betrieb die Cloud.

> **Ungetestet am echten Gerät.** Die Tests laufen ausschließlich gegen Fakes auf Loopback (siehe unten). Die Zuordnung der
> MIoT-Adressen stammt aus den öffentlichen MIoT-Spezifikationen der Modelle (miot-spec.org) und der Dokumentation der
> Home-Assistant-Integration [Tasshack/dreame-vacuum](https://github.com/Tasshack/dreame-vacuum); der eigene Code ist neu geschrieben.
> Rückmeldungen von echten Geräten sind willkommen.

## Was es kann

Ein Gerät je Saugroboter (beliebig viele), Kennung = miIO-Geräte-ID (bleibt auch bei neuer IP-Adresse gleich). Welche Funktionen ein Gerät hat,
findet das Plugin **durch Nachfragen** heraus (Abschnitt „Erkennung“); die Modelltabelle (übernächster Abschnitt) bleibt als Grundlage und
Rückfall. Angelegt wird nur, was das Gerät beantwortet.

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

### Funktionen aus der Erkennung (ab 0.4.0)

Ziel ist der Funktionsumfang der Home-Assistant-Integration [Tasshack/dreame-vacuum](https://github.com/Tasshack/dreame-vacuum) ohne Karten.
Die Werte, Einheiten und Optionen stammen aus deren Quellcode (`dreame/types.py`, `const.py`, `device.py`, `sensor.py`, `switch.py`,
`select.py`, `number.py`, `button.py`, `time.py`, Stand `fec086caf064f2681e8bcc7be20a0d0ef54f444d`). Alle Namen sind deutsch und englisch
(nach Systemsprache), die Schlüssel stabil in snake_case; die Schlüssel der Version 0.3 sind unverändert.

| Art | Schlüssel (siid/piid) |
|---|---|
| **Sensoren** (Klartext über `value_labels`, die Kennung bleibt stabil) | `status` 4/1, `task_status` 4/7, `charging_status` 3/2 (bei 100 % „vollständig geladen“), `relocation_status` 4/20, `self_wash_base_status` 4/25 (Waschen, Trocknen, Wasser nachfüllen …), `auto_empty_status` 15/5, `dust_collection` 15/3, `drainage_status` 4/60, `station_drainage_status` 27/5, `low_water_warning` 4/41, `task_type` 4/58 (Diagnose), `mop_pad` 4/6, `clean_water_tank` 27/1, `dirty_water_tank` 27/2, `dust_bag` 27/3, `detergent_status` 27/4, `drying_progress` 4/64, `mapping_time` 4/2 (nur während der Kartierung, sonst „nicht verfügbar“), Firmware (Diagnose; über die Cloud aus der Geräteliste) |
| **Fehler** | `error` 2/2: der Wert ist eine stabile, sprachunabhängige Kennung wie Tasshacks Fehlernamen (`no_error`, `wet_mop_pad`, `brush` …), `value_labels` liefern den Text (de/en); im Zustand `code` (Nummer nach der Normalisierung) und `raw_code` (die Nummer des Geräts). Ein unbekannter Code ist `unknown`. Normalisierung wie Tasshack (`device.py`): die Fehlerliste 4/18 zuerst, ignorierte Warnungen und die „Legacy“-Warncodes je Modell aus Tasshacks Modelltabelle (`modelcaps_gen.go`; der r2469x hat Legacy-Codes: 84 wird zu `check_mop_install`, 85 zu `dirty_water_tank_full`; 112 `wet_mop_pad` ist ein echter Fehler und wird angezeigt), „unbekannte Warnung“ (122) und – bei Modellen ohne Legacy-Codes – 84 sind kein Fehler (`no_error`), ebenso „Akku schwach“ beim Laden und „Wischpad abnehmen“ an der Waschstation. Tabelle: alle rund 140 Codes der Integration |
| **Verschleißteile, Zähler** | wie bisher (Haupt-/Seitenbürste, Filter, Sensoren, ggf. Wischpad: % und Restzeit h; Reinigungen, Fläche, Zeit gesamt) |
| **Schalter** (geschrieben als 0/1) | `resume_cleaning` 4/11, `carpet_boost` 4/12, `obstacle_avoidance` 4/21, `customized_cleaning` 4/26, `child_lock` 4/27, `self_clean` 4/34, `auto_water_refilling` 4/51, `dnd` (5/4 oder 5/1), `off_peak_charging` 3/3; aus der Einstellungsliste 4/50: `auto_drying` (AutoDry), `collision_avoidance` (LessColl), `floor_direction_cleaning` (MaterialDirectionClean), `mop_extend` (MopExtrSwitch), `gap_cleaning_extension` (LacuneMopScalable), `mopping_under_furnitures` (MopScalable2) |
| **Auswahlen** | `cleaning_mode` (4/23, gepackt), `mop_pad_humidity` (4/23 gepackt oder 28/1), `carpet_cleaning` 4/36 (nur „Umfahren“, „Anpassen“, ggf. „Wischpad abnehmen“; „Ignorieren“ wäre 4/33 = 0 wie bei Tasshack, hängt aber an Modellfähigkeiten und wird nicht angeboten), `drying_time` 4/40 (2h–4h, Tasshacks Standardliste), `mop_wash_level` 4/46, `auto_empty_mode` 15/1 (schreibbar nur aus / Standard / niedrige Häufigkeit: 0, 1 und 3 bedeuten in Tasshacks beiden Listen dasselbe; 2, 4, 5 werden angezeigt, nicht angeboten); aus 4/50: `mop_extend_frequency` (ExtrFreq), `self_clean_frequency` (BackWashType), `cleaning_route` (CleanRoute), `cleangenius` (SmartHost); dazu wie bisher `suction` |
| **Sperren** | Wo Tasshack eine Einstellung sperrt (`PROPERTY_AVAILABILITY`), meldet das Plugin „nicht verfügbar“: Saugstufe beim Wischen, Kartierung oder aktivem CleanGenius; Reinigungsmodus beim Kartieren, CleanGenius oder Rückfahrt zum Waschen; Wischpad-Feuchtigkeit/Feuchtigkeitsstufe ohne Wischpad, beim Saugen, Kartieren, CleanGenius; Trocknungszeit bei ausgeschalteter Auto-Trocknung; Mopp-Waschmodus und Selbstreinigungsfrequenz bei ausgeschalteter Selbstreinigung; Trocknungsfortschritt nur beim Trocknen; individuelle Reinigung bei laufender Aufgabe. (Deshalb zeigt das Plugin für den r2469x bei aktivem CleanGenius Saugstufe, Reinigungsmodus und Feuchtigkeit „nicht verfügbar“ – wie Home Assistant. Tasshacks Tabelle führt für den r2469x keine ignorierten Warnungen; ein 112 im Plugin ist also kein Fehler des Plugins.) |
| **Zahlen** | `volume` 7/1 (0–100 %, spielt nach dem Setzen einen Ton wie Tasshack), `wetness_level` 28/1 (1–32), `self_clean_area` (m²) und `self_clean_time` (min) aus 4/23, je nach Selbstreinigungsfrequenz verfügbar |
| **Zeiten** | `dnd_start`, `dnd_end` (5/4 oder 5/2, 5/3), `off_peak_charging_start`, `off_peak_charging_end` (3/3) als Text `HH:MM` (Typ `text` mit Muster; das SDK hat keinen Zeit-Typ) |
| **Tasten** (Kartierung, Selbstreparatur, Basisstation reinigen, Entwässerung werden als Diagnose, also deaktiviert, angelegt) | `reset_main_brush`/`reset_side_brush`/`reset_filter`/`reset_sensor`/`reset_mop_pad` (Aktionen 9/1, 10/1, 11/1, 16/1, 18/1), `start_auto_empty` 15/1, `toggle_washing` und `toggle_drying` (Aktion 4/4 mit „2,1“ / „1,0“ / „1,1“ und „3,1“ / „3,0“), `start_draining` („7,1“), `base_station_cleaning` („5,1“), `base_station_self_repair` (Eigenschaft 99/8 = `{"bittest":[17,0]}`), `clear_warning` (Aktion 4/3 mit `[<Code>]`, sonst 4/60 = 0 oder 4/41 = 1), `start_mapping` (Aktion 4/1) |

**Gepackter Reinigungsmodus (4/23):** Bei Robotern mit Wischstation liegen Reinigungsmodus, Selbstreinigungswert und Wasserstufe in *einer*
Zahl. Das Plugin übernimmt Tasshacks `split_group_value`/`combine_group_value` (Modus = unteres Byte, mit „Wischpad-Anhebung“ die unteren zwei
Bits; Selbstreinigung = zweites Byte; Wasser = ab Bit 16) und liest den Wert vor jedem Schreiben frisch. Mit Wischpad-Anhebung (Station mit
Selbstwäsche **und** Absaugung) ist 0 „Saugen und Wischen“ und 2 „Saugen“. Wo das Gerät 28/1 (Feuchtigkeitsstufe) kennt, setzt die Auswahl der
Wischpad-Feuchtigkeit diese Stufe (5/16/27), wie Tasshack.

### Erkennung statt Tabelle

Beim (Neu-)Verbinden fragt das Plugin per `get_properties` jede Eigenschaft ab, die Tasshack für Dreame-Sauger kennt und die hier genutzt wird
(rund 80, in Blöcken: lokal 10, über die Cloud 15 je Anfrage; die langen JSON-Werte 3/3, 4/50 und 5/4 einzeln, wie Tasshacks
`BULK_PROPERTIES`), und liest die Schlüssel der Einstellungsliste 4/50. Angelegt wird, was **mit Code 0 und einem Wert** antwortet – wie bei
Tasshack, das Eigenschaften ohne Wert verwirft. Ein unbekanntes Modell bekommt seine Funktionen allein daraus; ein Modell der Tabelle behält
seine und verliert, was das Gerät nicht beantwortet. Der Ablauf:

- Das Ergebnis steht je Roboter in `probe.json` im Datenordner (eigene Datei, Rechte `0600`; `devices.json` bleibt unverändert und gültig).
- Erneut geprüft wird bei einem anderen Modell oder einer anderen Firmware (lokal aus `miIO.info`, über die Cloud aus der Geräteliste), nach
  30 Tagen und wenn die Datei fehlt oder beschädigt ist. Beim Entfernen des Roboters wird der Eintrag gelöscht.
- **Nur eindeutige Verneinungen zählen** (`-4001`, `-4003`). Timeouts, „Gerät offline“ (`-704042`, z. B. eine abgekoppelte Station) und andere Codes lassen eine Eigenschaft *unbestimmt*: dann wird nichts gespeichert, die Erkennung wird mit wachsendem Abstand wiederholt (1 Minute, 5, 30 Minuten, dann alle 6 Stunden), und bis dahin bleibt, was frühere Erkennungen fanden. Ergebnisse werden **vereinigt**, nie ersetzt (außer mit „Funktionen neu erkennen“). Funktionen aus der Modelltabelle entfernt die Erkennung nie (sie werden höchstens „nicht verfügbar“).
- Schlägt die Erkennung fehl, wird das Gerät trotzdem gemeldet (Modelltabelle bzw. letzter Stand) und später ergänzt; ist das Gerät nicht erreichbar, melden alle Funktionen „nicht verfügbar“ statt alter Werte.
- Auf der Plugin-Seite löscht **„Funktionen neu erkennen“** (je Roboter, Aktion `redetect`) den gespeicherten Stand (`probe.json`) und erkennt von vorn; bis zu einem eindeutigen Ergebnis gilt die Modelltabelle bzw. das, was eben erkannt wurde.
- Nach einem **Firmware-Wechsel** läuft die Erkennung erneut, **vereinigt** das Ergebnis aber mit dem alten Stand: was früher gefunden wurde, bleibt auch dann, wenn eine neue Firmware es nicht mehr beantwortet (zum Bereinigen: „Funktionen neu erkennen“).
- Bleibt die Erkennung unbestimmt, wird sie mit Abstand wiederholt: nach 1 Minute, dann 5 Minuten, 30 Minuten, danach alle 6 Stunden; das Log meldet es nur beim ersten Mal.
- Ist die Antwort nicht eindeutig (die Zustandseigenschaft 2/1 fehlt) oder das Modell der ersten Generation (`ma1808` …), gilt nur die Tabelle.
- Lokal (miIO) und über die Cloud läuft dasselbe (beide sind eine `rpc`-Verbindung).
- Funktionen, die Tasshack über Modellfähigkeiten (nicht über Eigenschaften) schaltet, sind **nicht** nachgebildet: Tasshacks Fähigkeitstabelle je
  Modell liegt in einer verschlüsselten Datei der Integration. Das Plugin nimmt stattdessen die Anwesenheit der Eigenschaft bzw. des Schlüssels der
  Einstellungsliste als Zeichen. Die Folge kann sein, dass ein Gerät eine Funktion angeboten bekommt, die Home Assistant für dasselbe Gerät
  ausblendet (oder umgekehrt); die Tabelle kann das mit `fNoMopPad` & Co. überstimmen (so beim `r2469x` für das Wischpad als Verschleißteil).

### Modelltabelle von Tasshack

`modelcaps_gen.go` enthält die Modellfähigkeiten aus Tasshacks Tabelle, die das Plugin braucht (ignorierte Warnungen = Fähigkeit 170, Legacy-Warncodes = 171, Wischpad-Anhebung = 64/15; je mit der ab welcher Firmware sie gelten). Erzeugt mit `tools/gen_modelcaps.py` aus `DEVICE_INFO` in `const.py` von Tasshack/dreame-vacuum (Commit fec086c; der Wert ist zlib/base64-komprimiertes JSON, das Skript beschreibt die Entpackung). Die **Anordnung des gepackten Reinigungsmodus** (zwei Modus-Bits mit Wischpad-Anhebung) wird genau einmal festgelegt, sobald die Erkennung eindeutig ist, und mit ihr gespeichert (`probe.json`, Feld `lift`); danach bestimmt sie zur Laufzeit nichts mehr neu (auch nicht bei 15/3 = 3). Die Regel ist Tasshacks (`types.py` 3299, 3352–3357, 3429–3433): Wischpad-Anhebung der Tabelle (64/15), oder Abnahme-Station (Tabelle 1 und 4/45 vorhanden), oder Selbstwäsche (4/25 vorhanden) mit Absaug-Station (15/3 vorhanden, Tabellenfähigkeit `auto_emptying` und Wert nicht 3 = „never“); fehlt 15/3 eindeutig, gilt die Tabelle. Angebotene Optionen und Schreibwerte benutzen dieselbe Festlegung. Solange sie unbestimmt ist (15/3 hat nicht geantwortet), sind die davon abhängigen Funktionen „nicht verfügbar“, und Schreiben wird abgelehnt statt zu raten. `resume_cleaning` schreibt 1/0 (Tasshacks Fähigkeit `auto_charging` wird in der Tabelle nie gesetzt). Modelle, die Tasshacks Tabelle nicht kennt, gelten nach dieser Regel als „ohne Wischpad-Anhebung“, auch mit Absaug-Station; ist das bei einem neuen Modell falsch, gehört es in die Modelltabelle (`models.go`). Nach dem Update auf 0.4.0 werden gespeicherte Erkennungen ohne `lift` einmal wiederholt.

### Abfrage (Polling)

Das Mindestintervall der Cloud bleibt 15 s. Je Abfrage werden nur die **schnellen** Werte gelesen (Zustand, Fehler, Akku, Laden, Status,
Aufgabenstatus, Station, Tanks, Saugstufe, gepackter Reinigungsmodus, laufende Zeit/Fläche: beim `r2469x` rund 25 Eigenschaften = 2 Anfragen über
die Cloud). Selten ändernde Werte (Verschleißteile, Zähler, Lautstärke, Schalter, Einstellungsliste, Nicht-stören-Zeiten, Nebentarif) werden alle
**5 Minuten** gelesen, nach einem Befehl des Plugins nur die davon berührten Eigenschaften. Selten ändernde Sensoren (Verschleiß, Zähler, Firmware, Tanks, Beutel) tragen `report_on_change`. Ein Wert, den eine Antwort auslässt, wird „nicht verfügbar“ (nie ein
alter Wert).

Der Zustand des Roboters (`state` im `vacuum`, Wert des Sensors „Zustand“) ist ein stabiler englischer Bezeichner, nicht die Zahl und
nicht der Text in Systemsprache: `sweeping`, `idle`, `paused`, `error`, `returning`, `charging`, `mopping`, `drying`, `washing`,
`returning_to_wash`, `building`, `sweeping_and_mopping`, `charging_completed`, `upgrading`, … (38 Werte; ein unbekannter Wert heißt
`unknown`). Die rohe Zahl steht daneben im Zustand (`code`). Automationen vergleichen mit dem Bezeichner; der Klartext (Deutsch/Englisch,
nach Systemsprache) kommt über `value_labels` und ändert eine Automation nie. Der **Fehler** ist die Ausnahme: sein Wert ist der Klartext in
Systemsprache (die Nummer steht im Zustand als `code`; wer vergleichen will, nimmt `code`). Bis 0.3 war der Wert die Nummer als Text.

Nach einem Befehl fragt das Plugin sofort und noch einmal nach zwei Sekunden ab. Auswahl und Schalter melden den neuen Wert sofort, die
nächste Abfrage korrigiert ihn, falls das Gerät etwas anderes meldet.

## Unterstützte Modelle

Das Plugin erkennt das Modell über `miIO.info` und wählt danach die Zuordnung. **Kein Modell wurde an einem echten Gerät ausprobiert**:
Die Zuordnung je Modell ist aus der öffentlichen MIoT-Spezifikation des Modells abgeleitet (Status „Spezifikation“), die Tests laufen nur
gegen Fakes. Ein Modell, das nicht in der Tabelle steht, bekommt das **generische Profil** (Status „generisch“) als Grundlage: Zustand, Fehler, Akku,
Lädt, Saugstufe, Reinigungsdauer und -fläche, Start, Pause, Stopp, Zur Station, Orten, Modell und Firmware – und dazu **alles, was die Erkennung
findet** (Verbrauchsteile, Zähler, Nicht stören, die Funktionen oben). Eine Eigenschaft, die ein Gerät nach der Erkennung nicht mehr beantwortet,
steht „nicht verfügbar“ (Grund `no_value`).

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
| `r2469x` (L10s Ultra Gen 2) | nicht aus einer Spezifikation, sondern aus dem, was die Home-Assistant-Integration für das Gerät zeigt: Saugstufe 4/4, Zähler, Bürsten/Filter, Sensoren reinigen, gepackter Reinigungsmodus; **kein** Wischpad als Verschleißteil; alles Weitere aus der Erkennung |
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

### Noch offen

- **Karten und Räume:** Kartenansichten, Raumlisten, aktueller Raum (kommt aus der Karte), Bodenmaterial und Sichtbarkeit je Raum,
  Raumnamen, Kartendrehung, Reinigungsverlauf, Zonen/Räume gezielt reinigen: nicht in diesem Schritt.
- Weitere Verschleißteile anderer Modelle (Tank-Filter, Silberionen, Abstreifer, Radwartung, Auflockerwalze, Walzenfilter, Wasserauslassfilter,
  Waschbrett, Reinigungsmittel-Menge) und Schalter/Auswahlen, die Home Assistant nur bei bestimmten Modellfähigkeiten zeigt (KI-Hinderniserkennung,
  Haustiererkennung, Teppicherkennung, Mehrstockwerk-Karte, Wassertemperatur, Mopp-Druck, Kurzbefehle …).
- Der **Entleerungsmodus** ist nur mit „aus / Standard / niedrige Häufigkeit“ schreibbar (0, 1, 3 gelten in beiden Tasshack-Listen); die weiteren Werte (hohe, intelligente, eigene Häufigkeit) werden angezeigt, nicht angeboten.
- Die Wertebereiche der Selbstreinigung folgen Tasshacks Grenzen (Fläche 10–35 m², 30 ohne Route, Zeit 10–50 min, bei Feuchtigkeitsstufe über 26 höchstens 20); die modellabhängigen Sonderfälle (kleiner Tank, feste Vorgaben) kennt das Plugin nicht.
- **Ungeprüft am Gerät** ist alles in diesem Abschnitt: die Werte stammen aus dem Quellcode von Tasshack, nicht aus einem Versuch mit
  einem Roboter. Besonders unsicher: die Schreibwerte der Tasten (Aktion 4/4), die Selbstreparatur (99/8), die Wertebereiche der Selbstreinigung
  (10–35 m², 10–50 min; Tasshack leitet sie je Modell ab), die Optionen der Trocknungszeit (2–4 h, Tasshacks Standardliste; Tasshack kennt je Modell auch 1–3, 3–5 oder eine
  Liste) und die Bedeutung von 4/23 bei Robotern ohne Wischpad-Anhebung.

## Einrichtung

Saugroboter werden in HomeSphere über **„Gerät hinzufügen“ → Dreame-Saugroboter hinzufügen** angelegt, mehrere sind möglich, auch
gemischt lokal und über die Cloud. Man muss keine IP-Adresse kennen. Es gibt zwei Wege; beide enden im selben Speicher (`devices.json`
im Datenordner des Plugins, Rechte `0600`), je Saugroboter ein Gerät (Kennung = miIO-Geräte-ID, bei Dreamehome `dh-<Cloud-Geräte-ID>`).
Welches Konto gemeint ist, hängt von der App ab, mit der der Roboter eingerichtet wurde: **Dreame-App → „Dreame-App (Dreamehome)“**,
Mi Home / Xiaomi Home → „Mi Home / Xiaomi Home“. Ein Mi-Home-Konto lässt sich nicht für die Dreame-App benutzen und umgekehrt.

### Weg 1: im Netzwerk suchen

Die Seite sendet eine miIO-Anfrage („Hello“, UDP 54321) als **Broadcast** in die privaten IPv4-Netze des Rechners, auf dem HomeSphere
läuft (und an 255.255.255.255), und sammelt drei Sekunden lang die Antworten: IP-Adresse und Geräte-ID je Gerät. Mit „Übernehmen“ trägt man
den **Geräte-Token** (32 Hexzeichen) und einen Namen ein; das Plugin prüft den Token, indem es das Gerät fragt (`miIO.info`; ein Gerät mit
anderem Token antwortet nicht), liest das Modell und legt den Roboter an. Bereits hinzugefügte Geräte sind markiert und zeigen ihr Modell.
Die Suche findet alle miIO-Geräte des Netzes; das Plugin nimmt nur Dreame-Saugroboter an (`dreame.vacuum.*`, auch `mova.vacuum.*` und
`trouver.vacuum.*` mit dem allgemeinen Profil).

### Weg 2: mit Cloud-Konto anmelden

Der Abschnitt „Mit Cloud-Konto anmelden“ fragt zuerst nach der **Kontoart**:

#### Dreame-App (Dreamehome)

Meldet sich mit E-Mail oder Telefonnummer, Passwort und Server-Region (Europa `eu`, China `cn`, USA `us`, Russland `ru`, Singapur `sg`,
Südkorea `kr`, Belarus `by`) im Dreamehome-Konto an, listet die Saugroboter des Kontos auf (`dreame.vacuum.*`, `mova.vacuum.*`,
`trouver.vacuum.*`) und bindet den gewählten ein. Der Roboter wird dann **über die Dreame-Cloud** abgefragt und gesteuert (HTTPS zu
`<region>.iot.dreame.tech:13267`, MIoT `get_properties` / `set_properties` / `action` wie lokal); er braucht dafür keine Verbindung zum
Heimnetz des Plugins, wohl aber das Internet. Die Funktionen sind dieselben wie lokal (gleiche Modelltabelle).

- **Gespeichert wird:** das Passwort **nicht**. In `dreamehome.json` im Datenordner (Rechte `0600`, atomar geschrieben) liegen nur der
  Refresh-Token und was die späteren Anfragen brauchen: Server-Region, `tenant_id`, `uid`, `region`/`lang`/`country` aus der Antwort und
  drei Fingerabdruck-Werte (aus dem Konto-Namen abgeleitete Hashes, nicht der Name selbst). Der Zugriffs-Token lebt nur im Speicher und wird
  nach einem Neustart über den Refresh-Token erneuert. `devices.json` führt den Roboter als `"source":"dreamehome"` mit `cloud_did`, ohne
  Host und Token.
- Diese Werte stehen in **keinem** Log, Fehlertext, Zustand, Geräteattribut, in keiner Aktionsantwort und nicht auf der Seite; die
  Schutzschicht entfernt Zugriffs- und Refresh-Token zusätzlich aus allem, was ans Log oder an den Kern geht. Die Anmeldung wird erst beim
  Hinzufügen des ersten Roboters gespeichert; vorher liegt sie nur zehn Minuten im Speicher (Sitzungskennung).
- **Es gibt ein Konto.** Eine neue Dreamehome-Anmeldung ersetzt die gespeicherte; Roboter, die das neue Konto nicht kennt, melden „nicht mehr
  im Dreamehome-Konto“. Entfernt man den **letzten** Dreamehome-Roboter in der Übersicht, löscht das Plugin `dreamehome.json` (und damit den
  Refresh-Token); das ist zugleich das „Abmelden“. Lokale und Mi-Home-Roboter berührt das nicht.
- **Abgelaufene Anmeldung:** Die Zugriffs-Token werden automatisch erneuert (kurz vor Ablauf und nach einem 401 der Cloud). Lehnt die Cloud
  den Refresh-Token ab (Passwortänderung, Abmeldung in der App, Ablauf), werden alle Funktionen des Roboters mit dem Grund „Dreamehome-Anmeldung
  abgelaufen: auf der Dreame-Plugin-Seite erneut anmelden“ „nicht verfügbar“; die Übersicht zeigt „Anmeldung erforderlich“. Das Plugin
  fragt dann nicht weiter nach (kein Dauerfeuer auf den Anmeldeserver), bis man sich über „Gerät hinzufügen“ erneut anmeldet und den
  Roboter wieder hinzufügt. Das gilt auch nach einem Neustart: aus dem gespeicherten Modell werden die Funktionen trotzdem als „nicht
  verfügbar“ gemeldet, statt alte Werte stehen zu lassen.
- **Erneut anmelden:** Meldet man sich mit dem Konto an, zu dem schon eingerichtete Dreamehome-Roboter gehören, übernimmt das Plugin die
  neue Anmeldung sofort; die Roboter verbinden sich ohne Neustart und ohne Entfernen wieder (Verlauf und Bindungen im Kern bleiben). Gehören
  gespeicherte Roboter nicht zum neuen Konto, warnt die Seite; sie melden „nicht mehr im Dreamehome-Konto“ und fragen nur alle 10 Minuten nach.
  Bei abgelaufener Anmeldung meldet jeder Roboter das einmal und bleibt dann still (keine Anfragen, keine wiederholten Meldungen), bis eine neue
  Anmeldung da ist. Kann die Anmeldung nicht gespeichert werden, steht das im Log und in der Übersicht („Anmeldung konnte nicht gespeichert
  werden“). Eine Erneuerung des Tokens läuft auch dann zu Ende, wenn die Abfrage, die sie ausgelöst hat, abgebrochen wurde; schlägt sie am
  Netz fehl, versuchen es die anderen Roboter des Kontos 20 Sekunden lang nicht erneut.
- **Abfrageintervall:** für Cloud-Roboter mindestens 15 Sekunden, auch wenn `poll_seconds` kleiner ist. Die Integration von Tasshack fragt
  alle 5–10 Sekunden, bekommt Änderungen aber zusätzlich per MQTT-Push; den hat dieses Plugin nicht. Befehle gehen sofort raus und stoßen
  eine Abfrage an. Lesende Anfragen werden nach einem Netzwerkfehler, 429, 502, 503 oder 504 einmal wiederholt, Befehle (`action`,
  `set_properties`) nie.
- **Protokoll:** nachgebaut nach dem Quellcode von
  [Tasshack/dreame-vacuum](https://github.com/Tasshack/dreame-vacuum), `custom_components/dreame_vacuum/dreame/protocol.py`, Klasse
  `DreameVacuumDreameHomeCloudProtocol` (Stand `fec086caf064f2681e8bcc7be20a0d0ef54f444d`): OAuth-Token-Endpunkt
  `/dreame-auth/oauth/token` (Passwort als `MD5(Passwort + Salt)`, Basic-Authorization der App, Tenant-Header, Refresh-Grant), Geräteliste
  `/dreame-user-iot/iotuserbind/device/listV2`, Befehle `/dreame-iot-com-<bindDomain-Präfix>/device/sendCommand` mit signiertem JSON-Rumpf.
  Die App-Konstanten (Salt, Client-Zugang, Signaturschlüssel) stehen dort in einer komprimierten Tabelle und sind im Code kommentiert.
  Das Verfahren ist nicht offiziell dokumentiert und kann sich ändern; Dreame kann Clients außerhalb der App aussperren.
  Die Tests laufen nur gegen einen `httptest`-Fake, nie gegen Dreame (Anmeldung, Refresh, Geräteliste, signierter Befehl, abgelaufener
  Token, 401, 5xx, Zeitüberschreitung).

#### Mi Home / Xiaomi Home

Meldet sich **einmalig** im Xiaomi-Konto an (Region wählbar: Europa `de`,
China `cn`, USA `us`, Singapur `sg`, Russland `ru`, Indien `i2`), liest die Dreame-Saugroboter des Kontos samt lokaler IP-Adresse und
Token und listet sie auf; „Hinzufügen“ übernimmt einen davon, ohne dass man etwas tippt. Kennt die Cloud die lokale Adresse nicht, sucht das
Plugin den Roboter über die Geräte-ID im Netz. Der Roboter wird danach **lokal** gesteuert.

- Das **Passwort** wird nur für diese Anmeldung benutzt (als MD5-Wert, wie der Anmeldedienst es verlangt) und nirgends gespeichert, geloggt
  oder zurückgegeben; auch die Sitzungsdaten der Anmeldung (`ssecurity`, `serviceToken`) werden nach dem Lesen der Geräteliste verworfen.
- Die **Token** verlassen das Plugin nie: die Seite bekommt eine Sitzungskennung (im Speicher, zehn Minuten gültig) und schickt sie mit der
  Geräte-ID zurück.
- Verlangt Xiaomi eine Bestätigung (Zwei-Schritt-Prüfung oder Captcha), zeigt die Seite „Bitte in der Mi-Home-App oder im Browser bestätigen
  und erneut anmelden“ mit dem Link, den Xiaomi liefert (nur `https` auf `xiaomi.com`/`mi.com`). Danach noch einmal anmelden.
- Die Geräteliste kommt vom Endpunkt `home/device_list` des Kontos (Standard-Zuhause). Geräte aus geteilten Zuhause oder fremden Konten haben
  oft keinen Token und sind dann nicht hinzufügbar.
- Das Anmeldeverfahren ist das der Xiaomi-Cloud-Token-Werkzeuge (`serviceLogin`, `serviceLoginAuth2`, signierte, RC4-verschlüsselte
  Anfrage); es ist nicht offiziell dokumentiert und kann sich ändern. Die Tests laufen nur gegen einen Fake der Endpunkte, nie gegen Xiaomi.
- Meldet man hier das Konto der Dreame-App an, lehnt Xiaomi es ab: Das Konto der Dreame-App ist kein Mi-Home-Konto.

#### Fehlermeldungen der Cloud-Anmeldung

Beide Wege nennen bei einem Fehler die Stelle und die Art, nie URL, Anfrage-Inhalt, Antwort-Inhalt oder Token:

- `login_failed` – Konto oder Passwort abgelehnt. Xiaomi: mit dessen `code` („code 70016“), Dreamehome: mit dem HTTP-Status („HTTP 400“).
  Der Text weist darauf hin, dass das Mi-Home-Konto nicht das der Dreame-App ist (und umgekehrt).
- `cloud_unreachable` – mit Schritt und Art: `dns` (Name nicht auflösbar), `connect` (keine Verbindung), `tls` (Zertifikatsfehler),
  `timeout` oder `http <Status>` (z. B. 503, 429). Schritte Xiaomi: 1 Anmeldeseite, 2 Anmeldung, 3 Bestätigung/Sitzung, 4 Geräteliste.
  Schritte Dreamehome: 1 Anmeldung/Token, 2 Geräteliste, 3 Befehl.
- `cloud_unexpected` – die Cloud antwortete, aber nicht wie erwartet („unexpected answer in step 2 (code 0, HTTP 404)“).

### Token ohne Cloud-Anmeldung

Für Weg 1 braucht man den Token von Hand (mit dem Dreamehome-Konto entfällt das: dort steuert die Cloud). Ist der Roboter in **Xiaomi Home / Mi Home**, liest das Werkzeug
[Xiaomi-cloud-tokens-extractor](https://github.com/PiotrMachowski/Xiaomi-cloud-tokens-extractor) die Token des eigenen Kontos aus (läuft auf
dem eigenen Rechner). Bei Geräten nur in **Dreamehome** beschreibt die Dokumentation von
[Tasshack/dreame-vacuum](https://github.com/Tasshack/dreame-vacuum) den Weg; das hängt vom Modell ab und wurde hier nicht geprüft. Der Token
ändert sich, wenn man den Roboter neu mit dem WLAN koppelt. Ein Token mit 96 Zeichen ist noch verschlüsselt; gebraucht wird die
entschlüsselte Fassung mit 32 Zeichen. Der Token ist ein Geheimnis: wer ihn kennt und im selben Netz sitzt, steuert den Roboter.

### Die Übersichtsseite

Die Plugin-Seite „Dreame Saugroboter“ listet die Saugroboter sortiert nach Name mit Modell, Verbindung („Lokal (miIO)“ oder
„Dreame-Cloud“), IP-Adresse (bei Cloud-Robotern „–“), Online-Zustand („Anmeldung erforderlich“, wenn die Dreamehome-Anmeldung abgelaufen
ist) und „Token hinterlegt“ bzw. „Anmeldung gespeichert“ (die Geheimnisse selbst werden nie angezeigt). „Entfernen“ (mit Rückfrage) löscht
den Roboter und sein Gerät; beim letzten Dreamehome-Roboter auch den gespeicherten Zugang.

### Ändert sich die IP-Adresse?

Antwortet ein hinzugefügter Roboter unter seiner gespeicherten Adresse nicht mehr (DHCP hat sie geändert), sucht das Plugin ihn nach zwei
fehlgeschlagenen Abfragen über seine Geräte-ID mit dem Hello-Broadcast (höchstens einmal pro Minute), wechselt zur neuen Adresse und
speichert sie. Antwortet unter der Adresse ein anderes Gerät, wird es nicht als dieser Roboter gemeldet, sondern ebenso gesucht.

### Plugin-Konfiguration

Die Felder der Plugin-Konfiguration sind alle optional:

- `poll_seconds`: Abfrageintervall in Sekunden, 5–3600, Standard 15 (gilt für alle Saugroboter; Cloud-Roboter fragen höchstens alle 15 s),
- `name`, `host`, `token`: **veraltet**, ein einzelner Saugroboter von Hand (Host und Token gehören zusammen). Er wird mit den hinzugefügten
  Robotern zusammengeführt; bei gleicher Adresse oder Geräte-ID gewinnt die Konfiguration, der gespeicherte Eintrag ist dann „verdeckt“.
  Ein so konfigurierter Roboter lässt sich in der Oberfläche nicht entfernen.

Beim Start meldet sich das Plugin sofort bereit; die erste Verbindung (Handshake, `miIO.info`) läuft im Hintergrund, ein Gerät erscheint in
HomeSphere, sobald der Roboter geantwortet hat. Die Plugin-Aktionen (alle nur Administratoren): `status` (Verbindungsstand je Roboter,
ohne Adresse und Token), `refresh`, `list`, `remove`, `discover`, `add`, `cloud_login` (`provider`: `dreamehome` oder `xiaomi`),
`add_cloud`.

### Netzwerk und Docker

- **Zugriff auf einen Roboter** (Abfragen, Befehle): miIO läuft über UDP zur IP-Adresse des Roboters. In einem Docker-Container reicht das
  normale Bridge-Netz (die Antwort findet über das Connection-Tracking zurück).
- **Suche per Broadcast** (Weg 1 und das Wiederfinden nach Adressänderung): Broadcasts bleiben im Bridge-Netz des Containers und erreichen das
  Heimnetz nicht. Dafür braucht der Container **Host-Netzwerk** (`network_mode: host`). Ohne Host-Netzwerk bleibt die Suche leer; Weg 2
  (Cloud) funktioniert trotzdem, ebenso das Hinzufügen mit bekannter IP-Adresse. Firewalls und VLANs müssen UDP 54321 zwischen Kern und
  Roboter erlauben.
- **Dreamehome-Cloud:** ausgehend HTTPS (TCP 443 zum Port 13267) zu `<region>.iot.dreame.tech`; sonst nichts. Das Plugin-Manifest
  deklariert keine Hosts, es gibt dort nichts einzutragen.
- Dem Roboter besser eine feste Adresse geben (DHCP-Reservierung), auch wenn das Plugin ihn wiederfindet.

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
- Cloud-Roboter: ein Netzwerkfehler, eine Antwort 429/5xx oder ein Roboter, der der Cloud nicht antwortet, verhält sich wie oben (Werte
  bleiben stehen, nach der zweiten fehlgeschlagenen Abfrage „nicht verfügbar“, Grund `no_response`). Eine abgelaufene Anmeldung macht
  die Funktionen sofort „nicht verfügbar“ (siehe Dreamehome oben).

## Grenzen

- **Keine Karte.** Kartendaten (Grundriss, Weg, Sperrzonen) werden weder gelesen noch gezeichnet.
- **Keine Raum-, Zonen- oder Punktreinigung.** Dafür sind Segment-IDs aus der Karte nötig; ohne Karte wären es geratene Zahlen. Das Plugin
  startet die normale Reinigung (Aktion 2/1).
- **Keine Zeitpläne, Kurzbefehle, Sprachpakete, Teppicherkennung, Hindernis-Einstellungen, Stationsfunktionen** (Absaugen, Waschen, Trocknen
  starten) und keine Zurücksetzen-Aktionen für Verbrauchsteile; „Nicht stören“ ist nur ein Schalter.
- **Kein Reinigungsmodus-Schalter** (Saugen/Wischen/beides): bei Modellen mit Wischstation ist er in 4/23 gepackt (siehe oben), bei den
  übrigen Modellen gibt es ihn nicht als eigene Eigenschaft.
- **Die Token liegen im Klartext in `devices.json`** im Datenordner des Plugins (Rechte `0600`), nicht im versiegelten Konfigurationsspeicher
  des Kerns; dieser kann Geheimnisse nur auf oberster Ebene der Konfiguration versiegeln, nicht in Listen. Die Datei ist Teil einer
  Datensicherung des Datenordners.
- **Lokal oder Dreamehome-Cloud.** Roboter ohne lokale miIO-Schnittstelle oder mit Firmware, die sie sperrt, lassen sich nur über das
  Dreamehome-Konto einbinden. Geräte nur in anderen Clouds (Mova- oder Trouver-App mit eigenem Konto) werden nicht unterstützt.
- **Cloud: ein Konto, kein Push.** Eine Dreamehome-Anmeldung zurzeit; Änderungen kommen durch Abfragen (mindestens 15 s), nicht per MQTT-Push.
- Die Reihenfolge der Auswahl-Optionen ist die Reihenfolge der Stufen (leise bis Turbo).

## Sicherheit

Der Dreamehome-Refresh-Token liegt in `dreamehome.json` (Rechte `0600`, atomar geschrieben, nicht im versiegelten Konfigurationsspeicher des
Kerns, aus demselben Grund wie die Geräte-Token) und wird nur an die Dreame-Cloud geschickt. Zugriffs- und Refresh-Token stehen in keinem
Fehlertext, Log, Zustand oder in einer Aktionsantwort; die Schutzschicht entfernt sie zusätzlich. Das Passwort wird nie gespeichert. Wer
den Datenordner lesen kann, kann sich mit dem Refresh-Token als das Dreamehome-Konto ausgeben, bis man sich in der App abmeldet oder das
Passwort ändert.

Der Token liegt in `devices.json` (Rechte `0600`, atomar geschrieben) oder, beim veralteten Einzelgerät, in der versiegelten Konfiguration, und wird nur zum Ableiten von Schlüssel und IV (MD5, wie das miIO-Protokoll es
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

Die Tests laufen gegen Fake-Geräte auf Loopback (`127.0.0.1`, UDP) und `httptest`-Fakes der Xiaomi- und der Dreamehome-Endpunkte, nie gegen
einen echten Roboter oder eine echte Cloud. Sie prüfen unter
anderem Paketaufbau und Entschlüsselung gegen einen unabhängig (Python `hashlib` und `openssl`) berechneten Vektor, Handshake und Stempel,
Zuordnung der Antworten über die Anfrage-ID, Wiederholungen, die JSON-Formen von `get_properties`, `set_properties` und `action`, die
Modelltabelle samt Rückfall, die Zuordnung der Befehle zu siid/aiid, die Beschriftungen und dass Token und Passwort nirgends auftauchen, Hello-Broadcast-Suche, Cloud-Anmeldung samt Zwei-Schritt- und Falsch-Passwort-Zweig,
RC4- und Signatur-Helfer gegen fest berechnete Vektoren, die Dreamehome-Anmeldung samt Refresh, Token-Ablauf (mit simulierter Uhr), 401, 5xx,
Zeitüberschreitung, Neustart ohne Passwort und Löschen des Zugangs, dass alte `devices.json`-Dateien unverändert geladen und geschrieben
werden, Hinzufügen, Entfernen, Speichern, mehrere Roboter und das Wiederfinden nach
Adressänderung.

Die Modelltabelle (`models.go`) entstand aus den veröffentlichten MIoT-Spezifikationen: je Modell die Dienste und Eigenschaften der
Spezifikation gegen die Adressen, die das Plugin liest.

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen (`git tag v0.1.0 && git push origin v0.1.0`).
3. Der Workflow `.github/workflows/release.yml` prüft, dass der Tag zur Version passt, baut den Kern (für `market pack`) aus dem
   öffentlichen HomeSphere-Repo, testet, paketiert für linux/amd64, linux/arm64 und darwin/arm64 und legt das GitHub-Release mit den
   Paketen an. Der Release baut gegen das SDK auf `main` von HomeSphere, nicht gegen den in `go.mod` festgehaltenen Stand.
4. HomeSphere erkennt das neue Release beim nächsten Abgleich; aktualisiert wird auf Klick.
