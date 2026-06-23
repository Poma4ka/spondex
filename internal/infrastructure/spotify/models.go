package spotify

type Artist struct {
	Name string `json:"name"`
}

type Track struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Artists []Artist `json:"artists"`
}

type TrackItem struct {
	Track Track `json:"track"`
}

type TracksResponse struct {
	Items []TrackItem `json:"items"`
}
