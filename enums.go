package main

import "strconv"

// enumVal is one value of a MIoT enumeration: the raw number, the stable
// identifier (what the capability reports and automations compare with) and
// the texts. The numbers and identifiers follow Tasshack/dreame-vacuum
// (custom_components/dreame_vacuum/dreame/types.py: the IntEnum classes;
// const.py: the *_TO_NAME tables), the texts are this plugin's.
type enumVal struct {
	code   int
	id     string
	de, en string
}

type enumDef []enumVal

// idOf is the identifier of a raw value; ok is false for a value the table
// does not know.
func (e enumDef) idOf(code int) (string, bool) {
	for _, v := range e {
		if v.code == code {
			return v.id, true
		}
	}
	return "", false
}

// codeOf is the raw value of an identifier.
func (e enumDef) codeOf(id string) (int, bool) {
	for _, v := range e {
		if v.id == id {
			return v.code, true
		}
	}
	return 0, false
}

// options are the identifiers in table order (for a select).
func (e enumDef) options() []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range e {
		if !seen[v.id] {
			seen[v.id] = true
			out = append(out, v.id)
		}
	}
	return out
}

// labels is value_labels: identifier -> text in the locale.
func (e enumDef) labels(locale string) map[string]string {
	out := make(map[string]string, len(e)+1)
	for _, v := range e {
		if _, dup := out[v.id]; !dup {
			out[v.id] = pick(locale, v.de, v.en)
		}
	}
	return out
}

// valueOf is what a sensor of the enum reports for a raw number: the
// identifier, or "unknown" for a value the table does not know.
func (e enumDef) valueOf(code int) string {
	if id, ok := e.idOf(code); ok {
		return id
	}
	return stateUnknown
}

// labelsWithUnknown adds the text of "unknown".
func (e enumDef) sensorLabels(locale string) map[string]string {
	out := e.labels(locale)
	out[stateUnknown] = pick(locale, "Unbekannt", "Unknown")
	return out
}

// codeText is a raw value as text, for an option the table lacks.
func codeText(code int) string { return strconv.Itoa(code) }

// Status of the robot (4/1, DreameVacuumStatus; the names of STATUS_CODE_TO_NAME).
var enumStatus = enumDef{
	{0, "idle", "Bereit", "Idle"}, {1, "paused", "Pausiert", "Paused"}, {2, "cleaning", "Reinigt", "Cleaning"},
	{3, "returning", "Fährt zur Station", "Returning"}, {4, "spot_cleaning", "Punktreinigung", "Spot cleaning"},
	{5, "follow_wall_cleaning", "Randreinigung", "Following the wall"}, {6, "charging", "Lädt", "Charging"},
	{7, "ota", "Firmware-Update", "Firmware update"}, {8, "fct", "Werkstest", "Factory test"},
	{9, "wifi_set", "WLAN-Einrichtung", "Wi-Fi setup"}, {10, "power_off", "Ausgeschaltet", "Powered off"},
	{11, "factory", "Werkseinstellung", "Factory mode"}, {12, "error", "Fehler", "Error"},
	{13, "remote_control", "Fernsteuerung", "Remote control"}, {14, "sleeping", "Schläft", "Sleeping"},
	{15, "self_repair", "Selbstreparatur", "Self-repair"}, {16, "factory_test", "Funktionstest", "Function test"},
	{17, "standby", "Bereitschaft", "Standby"}, {18, "room_cleaning", "Raumreinigung", "Room cleaning"},
	{19, "zone_cleaning", "Zonenreinigung", "Zone cleaning"}, {20, "spot_cleaning", "Punktreinigung", "Spot cleaning"},
	{21, "fast_mapping", "Schnelle Kartierung", "Fast mapping"}, {22, "cruising_path", "Patrouille (Pfad)", "Cruising a path"},
	{23, "cruising_point", "Patrouille (Punkt)", "Cruising to a point"}, {24, "summon_clean", "Reinigung am gerufenen Ort", "Cleaning at called position"},
	{25, "shortcut", "Kurzbefehl", "Shortcut"}, {26, "person_follow", "Folgt einer Person", "Following a person"},
	{27, "pet_guarding", "Haustierwache", "Guarding pets"}, {28, "auto_arrangement", "Räumt auf", "Arranging items"},
	{29, "smart_arrangement", "Räumt intelligent auf", "Smart arranging"}, {30, "zoned_arrangement", "Räumt eine Zone auf", "Arranging a zone"},
	{1501, "water_check", "Wasserprüfung", "Checking water"},
}

// Task status (4/7, DreameVacuumTaskStatus).
var enumTaskStatus = enumDef{
	{0, "completed", "Abgeschlossen", "Completed"}, {1, "cleaning", "Reinigung", "Cleaning"},
	{2, "zone_cleaning", "Zonenreinigung", "Zone cleaning"}, {3, "room_cleaning", "Raumreinigung", "Room cleaning"},
	{4, "spot_cleaning", "Punktreinigung", "Spot cleaning"}, {5, "fast_mapping", "Schnelle Kartierung", "Fast mapping"},
	{6, "cleaning_paused", "Reinigung pausiert", "Cleaning paused"}, {7, "zone_cleaning_paused", "Zonenreinigung pausiert", "Zone cleaning paused"},
	{8, "room_cleaning_paused", "Raumreinigung pausiert", "Room cleaning paused"}, {9, "spot_cleaning_paused", "Punktreinigung pausiert", "Spot cleaning paused"},
	{10, "map_cleaning_paused", "Kartenreinigung pausiert", "Map cleaning paused"}, {11, "docking_paused", "Rückkehr pausiert", "Docking paused"},
	{12, "mopping_paused", "Wischen pausiert", "Mopping paused"}, {13, "room_mopping_paused", "Raumwischen pausiert", "Room mopping paused"},
	{14, "zone_mopping_paused", "Zonenwischen pausiert", "Zone mopping paused"}, {15, "mopping_paused", "Wischen pausiert", "Mopping paused"},
	{16, "docking_paused", "Rückkehr pausiert", "Docking paused"}, {17, "docking_paused", "Rückkehr pausiert", "Docking paused"},
	{18, "docking_paused", "Rückkehr pausiert", "Docking paused"}, {20, "cruising_path", "Patrouille (Pfad)", "Cruising a path"},
	{21, "cruising_path_paused", "Patrouille (Pfad) pausiert", "Cruising a path paused"}, {22, "cruising_point", "Patrouille (Punkt)", "Cruising to a point"},
	{23, "cruising_point_paused", "Patrouille (Punkt) pausiert", "Cruising to a point paused"},
	{24, "summon_clean_paused", "Gerufene Reinigung pausiert", "Summon cleaning paused"},
	{25, "returning_to_install_mop", "Fährt zum Wischpad-Anbringen", "Returning to install the mop"},
	{26, "returning_to_remove_mop", "Fährt zum Wischpad-Abnehmen", "Returning to remove the mop"},
	{27, "station_cleaning", "Stationsreinigung", "Station cleaning"}, {30, "pet_finding", "Sucht das Haustier", "Looking for the pet"},
	{31, "auto_cleaning_washing_paused", "Waschen (Reinigung) pausiert", "Washing (auto cleaning) paused"},
	{32, "area_cleaning_washing_paused", "Waschen (Bereich) pausiert", "Washing (area cleaning) paused"},
	{33, "custom_cleaning_washing_paused", "Waschen (individuell) pausiert", "Washing (custom cleaning) paused"},
	{34, "picking_up_item", "Hebt einen Gegenstand auf", "Picking up an item"}, {35, "picking_up_item_paused", "Aufheben pausiert", "Picking up paused"},
	{36, "picking_up_item_success", "Gegenstand aufgehoben", "Item picked up"}, {37, "remote_pickup_initializing", "Fernaufheben startet", "Remote pickup starting"},
	{38, "remote_pickup_identifing", "Fernaufheben erkennt", "Remote pickup identifying"}, {39, "manual_remote_pickup", "Manuelles Fernaufheben", "Manual remote pickup"},
	{40, "automatic_remote_pickup", "Automatisches Fernaufheben", "Automatic remote pickup"}, {41, "remote_pickup_in_progress", "Fernaufheben läuft", "Remote pickup in progress"},
	{42, "remote_pickup_paused", "Fernaufheben pausiert", "Remote pickup paused"}, {43, "placing_item", "Legt einen Gegenstand ab", "Placing an item"},
	{44, "placing_item_paused", "Ablegen pausiert", "Placing paused"},
}

// Task type (4/58, DreameVacuumTaskType).
var enumTaskType = enumDef{
	{0, "idle", "Keine Aufgabe", "Idle"}, {1, "standard", "Standard", "Standard"}, {2, "standard_paused", "Standard pausiert", "Standard paused"},
	{3, "custom", "Individuell", "Custom"}, {4, "custom_paused", "Individuell pausiert", "Custom paused"},
	{5, "shortcut", "Kurzbefehl", "Shortcut"}, {6, "shortcut_paused", "Kurzbefehl pausiert", "Shortcut paused"},
	{7, "scheduled", "Zeitplan", "Scheduled"}, {8, "scheduled_paused", "Zeitplan pausiert", "Scheduled paused"},
	{9, "smart", "Intelligent", "Smart"}, {10, "smart_paused", "Intelligent pausiert", "Smart paused"},
	{11, "partial", "Teilreinigung", "Partial"}, {12, "partial_paused", "Teilreinigung pausiert", "Partial paused"},
	{13, "summon", "Gerufen", "Summon"}, {14, "summon_paused", "Gerufen pausiert", "Summon paused"},
	{15, "water_stain", "Wasserflecken", "Water stain"}, {16, "water_stain_paused", "Wasserflecken pausiert", "Water stain paused"},
	{17, "boosted_edge_cleaning", "Verstärkte Kantenreinigung", "Boosted edge cleaning"}, {18, "hair_compressing", "Haare verdichten", "Hair compressing"},
	{19, "large_particle_cleaning", "Grobschmutz", "Large particle cleaning"}, {20, "intensive_stain_cleaning", "Intensive Fleckenreinigung", "Intensive stain cleaning"},
	{21, "stain_cleaning", "Fleckenreinigung", "Stain cleaning"}, {22, "initial_deep_cleaning", "Erste Tiefenreinigung", "Initial deep cleaning"},
	{23, "initial_deep_cleaning_paused", "Erste Tiefenreinigung pausiert", "Initial deep cleaning paused"}, {24, "mop_pad_heating", "Wischpad heizt", "Mop pad heating"},
	{25, "cleaning_after_mapping", "Reinigung nach Kartierung", "Cleaning after mapping"}, {26, "small_particle_cleaning", "Feinschmutz", "Small particle cleaning"},
	{30, "changing_mop", "Wischpad wechseln", "Changing the mop"}, {31, "changing_mop_paused", "Wischpad-Wechsel pausiert", "Changing the mop paused"},
	{32, "floor_maintaining", "Bodenpflege", "Floor maintaining"}, {33, "floor_maintaining_paused", "Bodenpflege pausiert", "Floor maintaining paused"},
	{34, "arranging_items", "Räumt auf", "Arranging items"}, {35, "arranging_items_paused", "Aufräumen pausiert", "Arranging items paused"},
	{36, "intensive_hair_cleaning", "Intensive Haarreinigung", "Intensive hair cleaning"}, {37, "accessory_handling", "Zubehör-Handhabung", "Accessory handling"},
	{38, "increased_drum_speed_cleaning", "Reinigung mit höherer Walzendrehzahl", "Increased drum speed cleaning"},
	{39, "pressurized_cleaning", "Reinigung mit Druck", "Pressurized cleaning"}, {40, "steam_cleaning", "Dampfreinigung", "Steam cleaning"},
	{41, "steam_cleaning_paused", "Dampfreinigung pausiert", "Steam cleaning paused"},
}

// Charging status (3/2, DreameVacuumChargingStatus).
var enumCharging = enumDef{
	{1, "charging", "Lädt", "Charging"}, {2, "not_charging", "Lädt nicht", "Not charging"},
	{3, "charging_completed", "Vollständig geladen", "Charging completed"}, {5, "return_to_charge", "Fährt zum Laden", "Returning to charge"},
}

// Relocation status (4/20, DreameVacuumRelocationStatus).
var enumRelocation = enumDef{
	{0, "located", "Position bekannt", "Located"}, {1, "locating", "Ortet sich", "Locating"},
	{10, "failed", "Ortung fehlgeschlagen", "Failed"}, {11, "success", "Ortung erfolgreich", "Success"},
}

// Self-wash base status (4/25, DreameVacuumSelfWashBaseStatus).
var enumSelfWash = enumDef{
	{0, "idle", "Bereit", "Idle"}, {1, "washing", "Wäscht", "Washing"}, {2, "drying", "Trocknet", "Drying"},
	{3, "returning", "Roboter fährt zurück", "Returning"}, {4, "paused", "Pausiert", "Paused"},
	{5, "clean_add_water", "Frischwasser nachfüllen", "Adding clean water"},
	{6, "returning_to_drain", "Fährt zum Wasserablassen", "Returning to drain"},
	{7, "returning_for_dry_mop", "Fährt zum Trocknen", "Returning to dry the mop"},
}

// Auto-empty status (15/5, DreameVacuumAutoEmptyStatus).
var enumAutoEmpty = enumDef{
	{0, "idle", "Bereit", "Idle"}, {1, "active", "Leert", "Emptying"},
	{2, "not_performed", "Nicht ausgeführt", "Not performed"}, {3, "returning", "Fährt zum Entleeren", "Returning"},
}

// Dust collection (15/3, DreameVacuumDustCollection; "never" is 3).
var enumDustCollection = enumDef{
	{0, "not_available", "Nicht verfügbar", "Not available"}, {1, "available", "Verfügbar", "Available"},
	{2, "over_use", "Überbeansprucht", "Over use"}, {3, "never", "Nie", "Never"},
}

// Drainage status (4/60, DreameVacuumDrainageStatus).
var enumDrainage = enumDef{
	{0, "idle", "Bereit", "Idle"}, {1, "draining", "Lässt Wasser ab", "Draining"},
	{2, "draining_successful", "Wasser abgelassen", "Draining successful"}, {3, "draining_failed", "Wasserablassen fehlgeschlagen", "Draining failed"},
}

// Station drainage status (27/5, DreameVacuumStationDrainageStatus).
var enumStationDrainage = enumDef{{0, "idle", "Bereit", "Idle"}, {1, "draining", "Lässt Wasser ab", "Draining"}}

// Low water warning (4/41, DreameVacuumLowWaterWarning; Tasshack reads 1 as no_warning).
var enumLowWater = enumDef{
	{0, "no_warning", "Keine Warnung", "No warning"}, {1, "no_warning", "Keine Warnung", "No warning"},
	{2, "no_water_left", "Kein Wasser mehr", "No water left"},
	{3, "no_water_left_after_clean", "Kein Wasser mehr nach der Reinigung", "No water left after cleaning"},
	{4, "no_water_for_clean", "Zu wenig Wasser für die Reinigung", "No water for cleaning"},
	{5, "low_water", "Wenig Wasser", "Low water"}, {6, "tank_not_installed", "Tank nicht eingesetzt", "Tank not installed"},
}

// Water tank / mop pad (4/6, DreameVacuumWaterTank; the "mop pad" sensor).
var enumWaterTank = enumDef{
	{0, "not_installed", "Nicht eingesetzt", "Not installed"}, {1, "installed", "Eingesetzt", "Installed"},
	{10, "mop_installed", "Wischpad eingesetzt", "Mop installed"}, {99, "in_station", "In der Station", "In station"},
}

// Clean water tank of the base (27/1).
var enumCleanTank = enumDef{
	{0, "installed", "Eingesetzt", "Installed"}, {1, "not_installed", "Nicht eingesetzt", "Not installed"},
	{2, "low_water", "Wenig Wasser", "Low water"}, {3, "installed", "Eingesetzt", "Installed"},
}

// Dirty water tank of the base (27/2).
var enumDirtyTank = enumDef{
	{0, "installed", "Eingesetzt", "Installed"}, {1, "not_installed_or_full", "Nicht eingesetzt oder voll", "Not installed or full"},
}

// Dust bag of the base (27/3).
var enumDustBag = enumDef{
	{0, "installed", "Eingesetzt", "Installed"}, {1, "not_installed", "Nicht eingesetzt", "Not installed"}, {2, "check", "Prüfen", "Check"},
}

// Detergent of the base (27/4).
var enumDetergent = enumDef{
	{0, "installed", "Eingesetzt", "Installed"}, {1, "disabled", "Deaktiviert", "Disabled"}, {2, "low_detergent", "Wenig Reinigungsmittel", "Low detergent"},
}

// Cleaning mode (the low bits of 4/23, DreameVacuumCleaningMode).
var enumCleaningMode = enumDef{
	{0, "sweeping", "Saugen", "Sweeping"}, {1, "mopping", "Wischen", "Mopping"},
	{2, "sweeping_and_mopping", "Saugen und wischen", "Sweeping and mopping"},
	{3, "mopping_after_sweeping", "Erst saugen, dann wischen", "Mopping after sweeping"},
}

// Mop pad humidity on a base with self-wash (the third byte of 4/23).
var enumHumidity = enumDef{
	{1, "slightly_dry", "Eher trocken", "Slightly dry"}, {2, "moist", "Feucht", "Moist"}, {3, "wet", "Nass", "Wet"},
}

// Carpet cleaning (4/36, DreameVacuumCarpetCleaning; CARPET_CLEANING_CODE_TO_NAME).
var enumCarpetCleaning = enumDef{
	{1, "avoidance", "Umfahren", "Avoidance"}, {2, "adaptation", "Anpassen", "Adaptation"},
	{3, "remove_mop", "Wischpad abnehmen", "Remove the mop"},
	{4, "adaptation_without_route", "Anpassen ohne Route", "Adaptation without route"},
	{5, "vacuum_and_mop", "Saugen und wischen", "Vacuum and mop"}, {6, "ignore", "Ignorieren", "Ignore"}, {7, "cross", "Überqueren", "Cross"},
}

// Mop wash level (4/46, DreameVacuumMopWashLevel).
var enumMopWash = enumDef{
	{0, "water_saving", "Wassersparend", "Water saving"}, {1, "daily", "Täglich", "Daily"}, {2, "deep", "Tief", "Deep"},
}

// Mop extend frequency (auto-switch ExtrFreq, DreameVacuumMopExtendFrequency).
var enumMopExtend = enumDef{
	{7, "standard", "Standard", "Standard"}, {1, "intelligent", "Intelligent", "Intelligent"}, {2, "high", "Hoch", "High"},
}

// Self-clean frequency (auto-switch BackWashType, DreameVacuumSelfCleanFrequency).
var enumSelfCleanFreq = enumDef{
	{1, "by_area", "Nach Fläche", "By area"}, {2, "by_time", "Nach Zeit", "By time"},
	{3, "by_room", "Nach Raum", "By room"}, {4, "intelligent", "Intelligent", "Intelligent"},
}

// Cleaning route (auto-switch CleanRoute, DreameVacuumCleaningRoute).
var enumRoute = enumDef{
	{1, "standard", "Standard", "Standard"}, {2, "intensive", "Intensiv", "Intensive"},
	{3, "deep", "Tief", "Deep"}, {4, "quick", "Schnell", "Quick"},
}

// CleanGenius (auto-switch SmartHost, DreameVacuumCleanGenius).
var enumCleanGenius = enumDef{
	{0, "off", "Aus", "Off"}, {1, "routine_cleaning", "Routinereinigung", "Routine cleaning"}, {2, "deep_cleaning", "Tiefenreinigung", "Deep cleaning"},
}

// Auto-empty mode (15/1). Tasshack has two lists, chosen by a model
// capability: DreameVacuumAutoEmptyMode (0 off, 1 standard, 2 high, 3 low) and
// ...ModeV2 (0 off, 1 standard, 2 intelligent, 3 low, 4 custom, 5 high). 0, 1
// and 3 mean the same in both; the select offers only these (see catalog.go),
// the others are only shown.
var enumAutoEmptyMode = enumDef{
	{0, "off", "Aus", "Off"}, {1, "standard", "Standard", "Standard"},
	{2, "high_frequency_or_intelligent", "Hohe Häufigkeit oder intelligent", "High frequency or intelligent"},
	{3, "low_frequency", "Niedrige Häufigkeit", "Low frequency"},
	{4, "custom_frequency", "Eigene Häufigkeit", "Custom frequency"}, {5, "high_frequency", "Hohe Häufigkeit", "High frequency"},
}

// Drying time (4/40): hours as "<n>h".
var enumDryingTime = func() enumDef {
	var e enumDef
	for h := 1; h <= 5; h++ {
		id := strconv.Itoa(h) + "h"
		e = append(e, enumVal{h, id, id, id})
	}
	return e
}()
