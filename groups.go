package main

// Groups and featured values on the core's device page (sdk doc.go:
// attributes "group" and "featured"). The vacuum itself has no group: the
// core shows it as the main function at the top. A key without a group
// falls back to the core's own grouping by kind.

type groupName struct{ de, en string }

var (
	grpStatus   = groupName{"Status", "Status"}
	grpCleaning = groupName{"Reinigung", "Cleaning"}
	grpStation  = groupName{"Station", "Station"}
	grpSchedule = groupName{"Zeitpläne & Gerät", "Schedules & device"}
	grpActions  = groupName{"Aktionen", "Actions"}
	grpWear     = groupName{"Verschleiß", "Wear"}
	grpTotals   = groupName{"Statistik", "Statistics"}
	grpDiag     = groupName{"Diagnose", "Diagnostics"}
)

// capGroups maps every capability key to its group. Buttons form their own
// block "Aktionen", as on the page design.
var capGroups = map[string]groupName{
	"state": grpStatus, "error": grpStatus, "battery": grpStatus, "charging": grpStatus, "charging_status": grpStatus,
	"status": grpStatus, "task_status": grpStatus, "task_type": grpStatus, "relocation_status": grpStatus,

	"suction": grpCleaning, "water_volume": grpCleaning, "cleaning_mode": grpCleaning, "mop_pad_humidity": grpCleaning,
	"wetness_level": grpCleaning, "carpet_cleaning": grpCleaning, "cleaning_route": grpCleaning, "cleangenius": grpCleaning,
	"resume_cleaning": grpCleaning, "carpet_boost": grpCleaning, "obstacle_avoidance": grpCleaning,
	"collision_avoidance": grpCleaning, "customized_cleaning": grpCleaning, "floor_direction_cleaning": grpCleaning,
	"gap_cleaning_extension": grpCleaning, "mopping_under_furnitures": grpCleaning, "mop_extend": grpCleaning,
	"mop_extend_frequency": grpCleaning, "cleaning_time": grpCleaning, "cleaned_area": grpCleaning, "mapping_time": grpCleaning,

	"drying_time": grpStation, "mop_wash_level": grpStation, "self_clean_frequency": grpStation, "self_clean_area": grpStation,
	"self_clean_time": grpStation, "auto_empty_mode": grpStation, "self_clean": grpStation, "auto_drying": grpStation,
	"auto_water_refilling": grpStation, "self_wash_base_status": grpStation, "auto_empty_status": grpStation,
	"dust_collection": grpStation, "drainage_status": grpStation, "station_drainage_status": grpStation,
	"low_water_warning": grpStation, "clean_water_tank": grpStation, "dirty_water_tank": grpStation, "dust_bag": grpStation,
	"detergent_status": grpStation, "drying_progress": grpStation, "mop_pad": grpStation,

	"dnd": grpSchedule, "dnd_start": grpSchedule, "dnd_end": grpSchedule, "off_peak_charging": grpSchedule,
	"off_peak_charging_start": grpSchedule, "off_peak_charging_end": grpSchedule, "volume": grpSchedule, "child_lock": grpSchedule,

	"locate": grpActions, "start_auto_empty": grpActions, "toggle_washing": grpActions, "toggle_drying": grpActions,
	"start_draining": grpActions, "start_mapping": grpActions, "clear_warning": grpActions, "base_station_cleaning": grpActions,
	"base_station_self_repair": grpActions, "reset_main_brush": grpActions, "reset_side_brush": grpActions,
	"reset_filter": grpActions, "reset_sensor": grpActions, "reset_mop_pad": grpActions,

	"main_brush_life": grpWear, "side_brush_life": grpWear, "filter_life": grpWear, "sensor_life": grpWear, "mop_pad_life": grpWear,
	"main_brush_hours": grpWear, "side_brush_hours": grpWear, "filter_hours": grpWear, "sensor_hours": grpWear, "mop_pad_hours": grpWear,

	"total_cleanings": grpTotals, "total_area": grpTotals, "total_time": grpTotals,

	"firmware": grpDiag, "model": grpDiag, "cleaning_mode_raw": grpDiag, "water_volume_raw": grpDiag,
}

// featured are shown once more next to the vacuum at the top (the battery
// is shown there by the core anyway, by its display hint).
var featured = map[string]bool{"charging": true, "error": true}

// groupOf is the group of key in the locale, "" without one.
func groupOf(locale, key string) string {
	g, ok := capGroups[key]
	if !ok {
		return ""
	}
	return pick(locale, g.de, g.en)
}
