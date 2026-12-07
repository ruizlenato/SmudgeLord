package xiaohongshu

type Handler struct {
	username       string
	postID         string
	prefetchedBody []byte
}

type XiaohongshuData struct {
	Note struct {
		NoteDetailMap map[string]Note `json:"noteDetailMap"`
	} `json:"note"`
	NoteData struct {
		Data struct {
			NoteData NoteBody `json:"noteData"`
		} `json:"data"`
	} `json:"noteData"`
}

type Note struct {
	Note NoteBody `json:"note"`
}

type NoteBody struct {
	NoteID string `json:"noteId"`
	Desc   string `json:"desc"`
	Video  struct {
		Media struct {
			Stream VideoStream `json:"stream"`
		} `json:"media"`
		Image struct {
			FirstFrameFileid string `json:"firstFrameFileid"`
			ThumbnailFileid  string `json:"thumbnailFileid"`
		} `json:"image"`
	} `json:"video"`
	Type      string   `json:"type"`
	ImageList []Images `json:"imageList"`
	Title     string   `json:"title"`
	User      NoteUser `json:"user"`
}

type NoteUser struct {
	Nickname string `json:"nickname"`
	NickName string `json:"nickName"`
}

func (u NoteUser) displayName() string {
	if u.Nickname != "" {
		return u.Nickname
	}
	return u.NickName
}

type Images struct {
	URLDefault string      `json:"urlDefault"`
	URL        string      `json:"url"`
	InfoList   []ImageInfo `json:"infoList"`
	Height     int         `json:"height"`
	Width      int         `json:"width"`
	LivePhoto  bool        `json:"livePhoto"`
	Stream     VideoStream `json:"stream"`
}

type ImageInfo struct {
	ImageScene string `json:"imageScene"`
	URL        string `json:"url"`
}

func (img Images) bestURL() string {
	if img.URLDefault != "" {
		return img.URLDefault
	}
	if img.URL != "" {
		return img.URL
	}
	for _, info := range img.InfoList {
		if info.URL != "" {
			return info.URL
		}
	}
	return ""
}

type VideoStream struct {
	H264 []VideoInfo `json:"h264"`
	H265 []VideoInfo `json:"h265"`
	H266 []VideoInfo `json:"h266"`
	Av1  []VideoInfo `json:"av1"`
}

type VideoInfo *struct {
	Duration   int      `json:"duration"`
	Height     int      `json:"height"`
	Width      int      `json:"width"`
	MasterURL  string   `json:"masterUrl"`
	BackupURLs []string `json:"backupUrls"`
}
