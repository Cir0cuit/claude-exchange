package core

// NewsLateMarker is the name of a file in the state dir that the
// session-start digest leaves behind when gathering the news took longer
// than its time budget (a cold cache, for example the first start after an
// update). The session-start hook then starts a background sync at once,
// without its usual pause: that sync ends with the comparison and fills the
// cache, so the next start is fast and has the news.
const NewsLateMarker = "news-late"
