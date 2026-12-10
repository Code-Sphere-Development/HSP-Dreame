package main

import (
	"strconv"
	"strings"
)

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

// pick returns the German or the English text, by locale.
func pick(locale, de, en string) string {
	if normalizeLocale(locale) == "en" {
		return en
	}
	return de
}

// capNames are the capability names by key: {de, en}.
var capNames = map[string][2]string{
	"vacuum":        {"Saugroboter", "Vacuum"},
	"locate":        {"Orten", "Locate"},
	"state":         {"Zustand", "State"},
	"error":         {"Fehler", "Error"},
	"battery":       {"Akku", "Battery"},
	"charging":      {"Lädt", "Charging"},
	"suction":       {"Saugstufe", "Suction level"},
	"water_volume":  {"Wassermenge", "Water volume"},
	"cleaning_time": {"Reinigungsdauer", "Cleaning time"},
	"cleaned_area":  {"Gereinigte Fläche", "Cleaned area"},
	"dnd":           {"Nicht stören", "Do not disturb"},

	"main_brush_life": {"Hauptbürste", "Main brush"},
	"side_brush_life": {"Seitenbürste", "Side brush"},
	"filter_life":     {"Filter", "Filter"},
	"mop_pad_life":    {"Wischpad", "Mop pad"},
	"sensor_life":     {"Sensoren reinigen", "Sensor cleaning"},

	"main_brush_hours": {"Hauptbürste Restzeit", "Main brush time left"},
	"side_brush_hours": {"Seitenbürste Restzeit", "Side brush time left"},
	"filter_hours":     {"Filter Restzeit", "Filter time left"},
	"mop_pad_hours":    {"Wischpad Restzeit", "Mop pad time left"},
	"sensor_hours":     {"Sensoren Restzeit", "Sensor cleaning time left"},

	"total_cleanings": {"Reinigungen gesamt", "Total cleanings"},
	"total_area":      {"Fläche gesamt", "Total area"},
	"total_time":      {"Reinigungszeit gesamt", "Total cleaning time"},

	"firmware":          {"Firmware-Version", "Firmware version"},
	"model":             {"Modell", "Model"},
	"cleaning_mode_raw": {"Reinigungsmodus (Rohwert)", "Cleaning mode (raw)"},
	"water_volume_raw":  {"Wassermenge (Rohwert)", "Water volume (raw)"},
}

func capName(locale, key string) string {
	n, ok := capNames[key]
	if !ok {
		return key
	}
	return pick(locale, n[0], n[1])
}

// stateName is the stable identifier of a state value (property 2/1) and
// its texts. The identifier is what the capabilities report (and what
// automations compare against); the raw number is reported next to it.
var stateName = map[int]struct{ id, de, en string }{
	1:  {"sweeping", "Saugt", "Sweeping"},
	2:  {"idle", "Bereit", "Idle"},
	3:  {"paused", "Pausiert", "Paused"},
	4:  {"error", "Fehler", "Error"},
	5:  {"returning", "Fährt zur Station", "Returning to dock"},
	6:  {"charging", "Lädt", "Charging"},
	7:  {"mopping", "Wischt", "Mopping"},
	8:  {"drying", "Trocknet", "Drying"},
	9:  {"washing", "Wäscht das Wischpad", "Washing the mop"},
	10: {"returning_to_wash", "Fährt zum Waschen", "Returning to wash"},
	11: {"building", "Erstellt Karte", "Building map"},
	12: {"sweeping_and_mopping", "Saugt und wischt", "Sweeping and mopping"},
	13: {"charging_completed", "Vollständig geladen", "Fully charged"},
	14: {"upgrading", "Firmware-Update", "Updating firmware"},
	15: {"clean_summon", "Reinigung am gerufenen Ort", "Cleaning at called position"},
	16: {"station_reset", "Station wird zurückgesetzt", "Resetting station"},
	17: {"returning_install_mop", "Fährt zum Wischpad-Anbringen", "Returning to install the mop"},
	18: {"returning_remove_mop", "Fährt zum Wischpad-Abnehmen", "Returning to remove the mop"},
	19: {"water_check", "Wasserprüfung", "Checking water"},
	20: {"clean_add_water", "Frischwasser nachfüllen", "Adding clean water"},
	21: {"washing_paused", "Waschen pausiert", "Washing paused"},
	22: {"auto_emptying", "Leert den Staubbehälter", "Emptying the dust bin"},
	23: {"remote_control", "Fernsteuerung", "Remote control"},
	24: {"smart_charging", "Intelligentes Laden", "Smart charging"},
	25: {"second_cleaning", "Zweiter Durchgang", "Second pass"},
	26: {"human_following", "Folgt einer Person", "Following a person"},
	27: {"spot_cleaning", "Punktreinigung", "Spot cleaning"},
	28: {"returning_auto_empty", "Fährt zum Entleeren", "Returning to empty"},
	29: {"waiting_for_task", "Wartet auf Aufgabe", "Waiting for task"},
	30: {"station_cleaning", "Stationsreinigung", "Station cleaning"},
	31: {"returning_to_drain", "Fährt zum Wasserablassen", "Returning to drain"},
	32: {"draining", "Lässt Wasser ab", "Draining"},
	33: {"auto_water_draining", "Automatisches Wasserablassen", "Automatic water draining"},
	34: {"emptying", "Leert", "Emptying"},
	35: {"dust_bag_drying", "Trocknet den Staubbeutel", "Drying the dust bag"},
	36: {"dust_bag_drying_paused", "Staubbeutel-Trocknung pausiert", "Dust bag drying paused"},
	37: {"heading_to_extra_cleaning", "Fährt zur Nachreinigung", "Heading to extra cleaning"},
	38: {"extra_cleaning", "Nachreinigung", "Extra cleaning"},
}

// stateUnknown is the identifier of a state value the table does not know.
const stateUnknown = "unknown"

// stateID is the identifier of a state value.
func stateID(code int) string {
	if s, ok := stateName[code]; ok {
		return s.id
	}
	return stateUnknown
}

// stateLabels is value_labels of the state sensor: identifier -> text.
func stateLabels(locale string) map[string]string {
	out := map[string]string{stateUnknown: pick(locale, "Unbekannt", "Unknown")}
	for _, s := range stateName {
		out[s.id] = pick(locale, s.de, s.en)
	}
	return out
}

// errorText is the text of a fault code (property 2/2): {de, en}. The codes
// follow the table of the Home Assistant integration; the list is long, so
// closely related codes share a text.
var errorText = map[int][2]string{
	0: {"Kein Fehler", "No error"},
	1: {"Absturzsensor ausgelöst", "Drop sensor triggered"}, 2: {"Klippensensor ausgelöst", "Cliff sensor triggered"},
	3: {"Stoßfänger klemmt", "Bumper stuck"}, 4: {"Roboter steht schief", "Robot is tilted"},
	5: {"Stoßfänger wiederholt ausgelöst", "Bumper triggered repeatedly"},
	6: {"Absturzsensor wiederholt ausgelöst", "Drop sensor triggered repeatedly"},
	7: {"Optischer Flusssensor defekt", "Optical flow sensor error"},
	8: {"Staubbehälter fehlt", "Dust bin missing"}, 9: {"Wassertank fehlt", "Water tank missing"},
	10: {"Wassertank leer", "Water tank empty"}, 11: {"Staubbehälter voll", "Dust bin full"},
	12: {"Hauptbürste blockiert", "Main brush tangled"}, 13: {"Seitenbürste blockiert", "Side brush tangled"},
	14: {"Lüfter defekt", "Fan error"},
	15: {"Linker Radmotor defekt", "Left wheel motor error"}, 16: {"Rechter Radmotor defekt", "Right wheel motor error"},
	17: {"Roboter kann sich nicht drehen", "Robot cannot turn"}, 18: {"Roboter kommt nicht vorwärts", "Robot cannot move forward"},
	19: {"Ladestation nicht gefunden", "Charging station not found"}, 20: {"Akku schwach", "Battery low"},
	21: {"Ladefehler", "Charging error"}, 22: {"Akkustand nicht lesbar", "Battery level error"},
	23: {"Systemfehler", "System error"}, 24: {"Kamera verdeckt", "Camera blocked"},
	25: {"Bewegungsfehler", "Movement error"}, 26: {"Flusssensor verdeckt", "Flow sensor blocked"},
	27: {"Infrarotsensor verdeckt", "Infrared sensor blocked"}, 28: {"Ladestation ohne Strom", "Charging station has no power"},
	29: {"Akkufehler", "Battery fault"}, 30: {"Lüfterdrehzahl fehlerhaft", "Fan speed error"},
	31: {"Linke Raddrehzahl fehlerhaft", "Left wheel speed error"}, 32: {"Rechte Raddrehzahl fehlerhaft", "Right wheel speed error"},
	33: {"Beschleunigungssensor defekt", "Accelerometer error"}, 34: {"Gyroskop defekt", "Gyroscope error"},
	35: {"Gyroskop defekt", "Gyroscope error"},
	36: {"Linker Magnetsensor defekt", "Left magnet sensor error"}, 37: {"Rechter Magnetsensor defekt", "Right magnet sensor error"},
	38: {"Flusssensor defekt", "Flow sensor error"}, 39: {"Infrarotsensor defekt", "Infrared sensor error"},
	40: {"Kamera defekt", "Camera error"}, 41: {"Starkes Magnetfeld erkannt", "Strong magnetic field detected"},
	42: {"Wasserpumpe defekt", "Water pump error"}, 43: {"Uhrenfehler", "Clock error"},
	44: {"Taste automatisch ausgelöst", "Button triggered automatically"}, 45: {"Spannungsfehler", "Voltage error"},
	46: {"Kamera inaktiv", "Camera idle"}, 47: {"Roboter blockiert", "Robot blocked"},
	48: {"Lasersensor defekt", "Laser sensor error"}, 49: {"Lasersensor-Abdeckung blockiert", "Laser sensor cover blocked"},
	50: {"Wasserpumpe defekt", "Water pump error"}, 51: {"Filter verstopft", "Filter blocked"},
	54: {"Kantensensor-Fehler", "Edge sensor error"}, 55: {"Teppichsensor-Fehler", "Carpet sensor error"},
	56: {"Laserfehler", "Laser error"}, 57: {"Kantensensor-Fehler", "Edge sensor error"},
	58: {"Ultraschallsensor-Fehler", "Ultrasonic sensor error"}, 59: {"Roboter in Sperrzone", "Robot is in a no-go zone"},
	61: {"Route blockiert", "Route blocked"}, 62: {"Route blockiert", "Route blocked"},
	63: {"Roboter blockiert", "Robot blocked"}, 64: {"Roboter blockiert", "Robot blocked"},
	65: {"Roboter in Sperrbereich eingeschlossen", "Robot trapped in restricted area"},
	66: {"Roboter in Sperrbereich eingeschlossen", "Robot trapped in restricted area"},
	67: {"Roboter in Sperrbereich eingeschlossen", "Robot trapped in restricted area"},
	68: {"Wischpad abnehmen", "Remove the mop pad"}, 69: {"Wischpad fehlt", "Mop pad missing"}, 70: {"Wischpad fehlt", "Mop pad missing"},
	71: {"Wischpad dreht sich nicht", "Mop pad is not rotating"}, 72: {"Wischpad dreht sich nicht", "Mop pad is not rotating"},
	74: {"Wischpad-Montage fehlgeschlagen", "Mop pad installation failed"},
	75: {"Wegen niedrigem Akku ausgeschaltet", "Powered off, battery low"},
	76: {"Schmutzwassertank fehlt", "Dirty water tank missing"}, 78: {"Roboter in verstecktem Raum", "Robot in hidden room"},
	79: {"Lasersensor fährt nicht aus", "Laser sensor cannot lift"},
	80: {"Roboter steckt fest", "Robot is stuck"}, 81: {"Roboter steckt wiederholt fest", "Robot is stuck repeatedly"},
	82: {"Rutschiger Boden", "Slippery floor"}, 84: {"Unbekannter Fehler", "Unknown error"},
	85: {"Wischpad-Montage prüfen", "Check mop pad installation"}, 86: {"Schmutzwassertank voll", "Dirty water tank full"},
	88: {"Ausfahrbares Bein klemmt", "Retractable leg stuck"}, 89: {"Interner Fehler", "Internal error"},
	90: {"Roboter steckt fest", "Robot is stuck"}, 91: {"Roboter steckt auf einem Tisch fest", "Robot is stuck on a table"},
	92:  {"Roboter steckt in einem Durchgang fest", "Robot is stuck in a passage"},
	93:  {"Roboter steckt an einer Schwelle fest", "Robot is stuck on a threshold"},
	94:  {"Roboter steckt in einer Senke fest", "Robot is stuck in a low area"},
	95:  {"Roboter steckt auf einer Rampe fest", "Robot is stuck on a ramp"},
	96:  {"Roboter steckt an einem Hindernis fest", "Robot is stuck on an obstacle"},
	97:  {"Roboter steckt an einem Haustier fest", "Robot is blocked by a pet"},
	98:  {"Roboter steckt auf glattem Boden fest", "Robot is stuck on a slippery surface"},
	99:  {"Roboter steckt auf einem Teppich fest", "Robot is stuck on a carpet"},
	101: {"Auffangbehälter voll", "Bin full"}, 102: {"Behälter offen", "Bin open"}, 103: {"Behälter offen", "Bin open"},
	104: {"Auffangbehälter voll", "Bin full"}, 105: {"Wassertank-Fehler", "Water tank error"},
	106: {"Schmutzwassertank-Fehler", "Dirty water tank error"}, 107: {"Wassertank trocken", "Water tank dry"},
	108: {"Schmutzwassertank-Fehler", "Dirty water tank error"},
	109: {"Schmutzwasserweg verstopft", "Dirty water channel blocked"}, 110: {"Schmutzwasserpumpe defekt", "Dirty water pump error"},
	111: {"Wischpad-Fehler", "Mop pad error"}, 112: {"Wischpad zu nass", "Mop pad too wet"},
	114: {"Wischpad reinigen", "Clean the mop pad"}, 116: {"Frischwasser niedrig", "Clean water level low"},
	117: {"Station nicht verbunden", "Station disconnected"}, 118: {"Schmutzwasser hoch", "Dirty water level high"},
	119: {"Waschwannen-Füllstand", "Washboard water level"}, 120: {"Kein Wischpad in der Station", "No mop pad in the station"},
	121: {"Staubbeutel voll", "Dust bag full"}, 122: {"Unbekannte Warnung", "Unknown warning"},
	123: {"Selbsttest fehlgeschlagen", "Self-test failed"}, 124: {"Waschwanne defekt", "Washboard not working"},
	125: {"Entleerung fehlgeschlagen", "Drainage failed"}, 126: {"Wischpad nicht erkannt", "Mop pad not detected"},
	127: {"Wischpad-Halterung defekt", "Mop holder error"}, 128: {"Stationsfehler", "Dock error"},
	129: {"Waschen fehlgeschlagen", "Washing failed"},
	200: {"Roboter hängt im Vorhang fest", "Robot is stuck in a curtain"},
	201: {"Randwischer dreht sich nicht", "Edge mop is not rotating"}, 202: {"Randwischer abgefallen", "Edge mop detached"},
	203: {"Fahrwerkanhebung defekt", "Chassis lift malfunction"}, 207: {"Interner Fehler", "Internal error"},
	209: {"Wischpad-Abdeckung defekt", "Mop cover error"}, 210: {"Wischwalze defekt", "Roller mop error"},
	212: {"Roboterarm gestoppt", "Robotic arm stopped"}, 213: {"Wassertank im Roboter leer", "Onboard water tank empty"},
	214: {"Schmutzwassertank im Roboter voll", "Onboard dirty water tank full"}, 215: {"Wischpad nicht angebracht", "Mop not installed"},
	217: {"Lasersensor defekt", "Laser sensor error"}, 218: {"Wischwalze defekt", "Roller mop error"},
	222: {"Auflockerwalze defekt", "Fluffing roller error"}, 223: {"Wischpad-Abdeckung defekt", "Mop cover error"},
	224: {"Wischpad-Abdeckung defekt", "Mop cover error"}, 225: {"Wischwalze defekt", "Roller mop error"},
	226: {"Hindernis blockiert den Roboter", "Blocked by an obstacle"}, 227: {"Filter am Wasserauslass prüfen", "Check the drainage outlet filter"},
	228: {"Haupträder defekt", "Main wheels error"}, 229: {"Interner Fehler", "Internal error"},
	230: {"Interner Fehler", "Internal error"}, 1000: {"Rückkehr zur Station fehlgeschlagen", "Return to charge failed"},
}

// errorName is the text of a fault code in the locale: the table's text, or
// "Fehler <n>" / "Error <n>" for a code it does not know.
func errorName(locale string, code int) string {
	if t, ok := errorText[code]; ok {
		return pick(locale, t[0], t[1])
	}
	return pick(locale, "Fehler ", "Error ") + strconv.Itoa(code)
}

// errorLabels is value_labels of the error sensor: the code as text (the
// reported value) -> description.
func errorLabels(locale string) map[string]string {
	out := make(map[string]string, len(errorText))
	for code, t := range errorText {
		out[strconv.Itoa(code)] = pick(locale, t[0], t[1])
	}
	return out
}

// Option identifiers of the suction levels and the water volume.
var (
	suctionDreame = []string{"quiet", "standard", "strong", "turbo"} // raw 0..3
	suctionLegacy = []string{"quiet", "standard", "medium", "strong"}
	waterLevels   = []string{"low", "medium", "high"} // raw 1..3
)

var optionTexts = map[string][2]string{
	"quiet": {"Leise", "Quiet"}, "standard": {"Standard", "Standard"}, "medium": {"Mittel", "Medium"},
	"strong": {"Stark", "Strong"}, "turbo": {"Turbo", "Turbo"},
	"low": {"Niedrig", "Low"}, "high": {"Hoch", "High"},
}

// optionLabels is value_labels of a select: option -> text.
func optionLabels(locale string, options []string) map[string]string {
	out := make(map[string]string, len(options))
	for _, o := range options {
		if t, ok := optionTexts[o]; ok {
			out[o] = pick(locale, t[0], t[1])
		}
	}
	return out
}
