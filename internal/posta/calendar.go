package posta

// Календарь: охват канала по часам (медиана просмотров по t.me/s/<канал>), прогноз просмотров, повторы в опубликованном,
// история канала (посты не через Posta) и «Заполнить дыры» — план из «Предложки» на свободные слоты.

const (
	reachDays          = 30
	reachMinPosts      = 10
	reachTrendPosts    = 30
	reachPages         = 3
	reachCacheSeconds  = 43200
	reachJobSeconds    = 900
	historyDays        = 7
	historyPages       = 12
	historyCacheSecond = 900
	repeatDays         = 60
	repeatTextMin      = 20
	FillMaxPosts       = 21
	fillMaxVideoRun    = 2
	minSecondsAhead    = 60
)
