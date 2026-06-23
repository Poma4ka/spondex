package yandex

type Artist struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Track struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Artists []Artist `json:"artists"`
}

type TracksResponse struct {
	Tracks []Track `json:"tracks"`
}
