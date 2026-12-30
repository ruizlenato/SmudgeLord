package twitter

type Handler struct {
	username         string
	postID           string
	forceSmallVideos bool
	forceBigVideos   bool
}

type TwitterAPIData *struct {
	Data struct {
		TweetResult *struct {
			Result `json:"result"`
		} `json:"tweetResult"`
	} `json:"data"`
}

type Result struct {
	Typename string  `json:"__typename"`
	Reason   *string `json:"reason"`
	RestID   string  `json:"rest_id"`
	Tweet    struct {
		Legacy Legacy `json:"legacy"`
	} `json:"tweet"`
	Core               Core `json:"core"`
	QuotedStatusResult *struct {
		Result `json:"result"`
	} `json:"quoted_status_result"`
	NoteTweet *struct {
		NoteTweetResults struct {
			Result struct {
				Text string `json:"text"`
			} `json:"result"`
		} `json:"note_tweet_results"`
	} `json:"note_tweet"`
	Legacy Legacy `json:"legacy"`
}

type Core struct {
	UserResults struct {
		Result struct {
			Legacy Legacy `json:"legacy"`
		} `json:"result"`
	} `json:"user_results"`
}

type NoteTweet *struct {
	IsExpandable     bool `json:"is_expandable"`
	NoteTweetResults struct {
		Result struct {
			Text string `json:"text"`
		} `json:"result"`
	} `json:"note_tweet_results"`
}

type Legacy *struct {
	FullText         string `json:"full_text"`
	ExtendedEntities struct {
		Media []Media `json:"media"`
	} `json:"extended_entities"`
	Name       string `json:"name"`
	ScreenName string `json:"screen_name"`
	Entities   struct {
		Urls []struct {
			URL         string `json:"url"`
			ExpandedURL string `json:"expanded_url"`
		} `json:"urls"`
		Description struct {
			Urls []interface{} `json:"urls"`
		} `json:"description"`
	} `json:"entities"`
	InReplyToStatusIDStr string `json:"in_reply_to_status_id_str"`
}

type Media struct {
	DisplayURL           string `json:"display_url"`
	ExpandedURL          string `json:"expanded_url"`
	MediaURLHTTPS        string `json:"media_url_https"`
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	ExtMediaAvailability struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"ext_media_availability"`
	OriginalInfo struct {
		Height int `json:"height"`
		Width  int `json:"width"`
	} `json:"original_info"`
	VideoInfo struct {
		Variants []VideoVariant `json:"variants"`
	} `json:"video_info"`
}

type VideoVariant struct {
	Bitrate     int    `json:"bitrate,omitempty"`
	ContentType string `json:"content_type"`
	URL         string `json:"url"`
}

type Size struct {
	H      int    `json:"h"`
	W      int    `json:"w"`
	Resize string `json:"resize"`
}

type FxTwitterAPIData struct {
	Code  int            `json:"code"`
	Tweet FxTwitterTweet `json:"tweet"`
}

type FxTwitterTweet struct {
	ID     string              `json:"id"`
	Type   string              `json:"type"`
	Reason string              `json:"reason"`
	Text   string              `json:"text"`
	Author FxTwitterAuthor     `json:"author"`
	Media  *FxTwitterMediaList `json:"media,omitempty"`
	Quote  *FxTwitterTweet     `json:"quote,omitempty"`
}

type FxTwitterAuthor struct {
	Name       string `json:"name"`
	ScreenName string `json:"screen_name"`
}

type FxTwitterMediaList struct {
	All []FxTwitterMedia `json:"all"`
}

type FxTwitterMedia struct {
	saveVariants []videoVariantRef
	URL          string            `json:"url"`
	ThumbnailURL string            `json:"thumbnail_url"`
	Width        int               `json:"width"`
	Height       int               `json:"height"`
	Type         string            `json:"type"`
	Formats      []FxTwitterFormat `json:"formats,omitempty"`
}

type FxTwitterFormat struct {
	URL       string `json:"url"`
	Bitrate   int    `json:"bitrate,omitempty"`
	Container string `json:"container"`
}

type VxTwitterTweet struct {
	TweetID        string           `json:"tweetID"`
	Text           string           `json:"text"`
	UserName       string           `json:"user_name"`
	UserScreenName string           `json:"user_screen_name"`
	MediaExtended  []VxTwitterMedia `json:"media_extended"`
	QRT            *VxTwitterTweet  `json:"qrt"`
}

type VxTwitterMedia struct {
	URL          string `json:"url"`
	ThumbnailURL string `json:"thumbnail_url"`
	Type         string `json:"type"`
	Size         struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"size"`
}
