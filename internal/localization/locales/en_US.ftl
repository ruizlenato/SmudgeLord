language-name = English (US)
language-flag = 🇺🇸
language-menu =
    <b>Current language:</b> { language-flag } { language-name }

    <b>Select below the language you want to use the bot.</b>
language-changed = The language has been changed successfully.
measurement-unit = m
start-button = Start a chat.
private-start-retry = Open a private chat with the bot, unblock it if needed, and send /start. Then try again.
start-message =
    Hello <b>{ $userFirstName }</b> — I'm <b>{ $botName }</b>, a bot with some useful and fun commands for you.

    <b>Source Code:</b> <a href='github.com/ruizlenato/smudgelord'>GitHub</a>
start-message-group =
    Hello, I'm <b>{ $botName }</b>
    I have a lot of cool features. To find out more, click on the button below and start a conversation with me.
language-button = Language
help-button = ❔Help
about-button =  ℹ️ About
donation-button = 💵 Donation
donate-message =
    <b>💸 Help keep the bot online with a donation.</b>
    <i>Thank you for considering to support!</i>

    <b>— PIX Key/PayPal Email:</b> <code>ruizlenato@proton.me</code>
    <i>If you're Brazilian, it's preferable to donate via PIX to avoid unnecessary PayPal fees.</i>

    <b>— Cryptocurrencies:</b>
    <b>Bitcoin:</b> <code>bc1q8a30tfxkhaklnpw6x4qk7fwctpzs8zf9qxhu59</code>
    <b>Ethereum:</b> <code>0x1336cD6C9e37820e016D007222E2F4110DD3b87f</code>
    <b>Solana:</b> <code>GL2cU5s5qBm8VogVuLYpML9yVK7cbWnJk8HpVbzUYgxx</code>

    If you have trouble copying any address, visit the website below to copy from there.
donate-website-button = 🌐 Copy addresses from website
news-channel-button = 📢 Channel
about-your-data-button = About your data
back-button = ↩️ Back
denied-button-alert = This button is not for you.
privacy-policy-button = 🔒 Privacy Policy
privacy-policy-group = To access SmudgeLord's privacy policy, <b>click on the button below.</b>
loading = <b>Loading...</b>
error-report =
    <b>{ $summary }</b>

    <b>Error ID:</b> <code>{ $errorId }</code>
    <b>Click below to report the error.</b>
error-report-alert = { $summary } Error ID: { $errorId }. Use the button in the message to report it.
error-report-button = 🐞 Report error
problem-report-button = Report problem
only-groups = This command can only be used in groups.
only-admins = You must be a group administrator to use this.
about-message =
    <b>— SmudgeLord</b>
    SmudgeLord (Smudge The Cat) is a cat that has become a meme on the internet. His fame arose from an image in which he is seen next to a woman shouting angrily

    <b>- Source code:</b> <a href='https://github.com/ruizlenato/SmudgeLord'>GitHub</a>
    <b>- Developer:</b> @ruizlenato
    <i>This project has no connection to Smudge The Cat, I'm just using his name and image because I'm a big fan of the cat.</i>

    <b>💸 Help keep the bot online, make a donation.</b>
    — <b>PIX Key/PayPal Email:</b> <code>ruizlenato@proton.me</code>
    <i>If you're Brazilian, it's preferable to donate via PIX to avoid unnecessary PayPal fees.</i>

    <b>— Cryptocurrencies:</b>
    <b>Bitcoin:</b> <code>bc1q8a30tfxkhaklnpw6x4qk7fwctpzs8zf9qxhu59</code>
    <b>Ethereum:</b> <code>0x1336cD6C9e37820e016D007222E2F4110DD3b87f</code>
    <b>Solana:</b> <code>GL2cU5s5qBm8VogVuLYpML9yVK7cbWnJk8HpVbzUYgxx</code>

    If you want to contribute in another way, with a card for example, click on the button below and you will be redirected to the Ko-Fi donation link.
privacy-policy-private =
    <b>SmudgeLord's Privacy Policy.</b>

    SmudgeLord was created with a commitment to ensuring transparency and trust for its users.
    I appreciate your trust and am dedicated to protecting your privacy.

    This privacy policy may be updated, and any changes will be communicated through the SmudgeLord Channel - @SmudgeLordChannel.
about-your-data =
    <b>About your data.</b>

    <b>1. Data collection.</b>
    The bot only collects essential information to provide a personalized experience.
    <b>The data collected includes:</b>
    - <b>Your Telegram user information:</b> User ID, first name, language, and username.
    - <b>Your settings in SmudgeLord:</b> Settings you have configured in the bot, such as your language and LastFM username,  all as provided by the user themselves.

    <b>2. Data usage.</b>
    The data collected by the bot is used exclusively to enhance the user experience and provide a more efficient service.
    - <b>Your Telegram user information</b> is used for identification and communication with the user.
    - <b>Your settings in SmudgeLord</b> are used to integrate and personalize the bot's services.

    <b>3. Data Sharing.</b>
    The data collected by the bot is not shared with third parties, except where required by law.
    All your data is stored securely.

    <b>Note:</b> Your Telegram user information is public information from the platform. We do not know your "real" data.
help-message =
    Here are all my modules.
    <b>To learn more about the modules, simply click on their names.</b>

    <b>Note:</b>
    Some modules have additional settings in groups.
    To learn more, send <code>/config</code> in a group where you're an administrator.
relative-duration-seconds = { $count ->
    [one] { $count } second
    *[other] { $count } seconds
}
relative-duration-minutes = { $count ->
    [one] { $count } minute
    *[other] { $count } minutes
}
relative-duration-hours = { $count ->
    [one] { $count } hour
    *[other] { $count } hours
}
relative-duration-days = { $count ->
    [one] { $count } day
    *[other] { $count } days
}
relative-duration-weeks = { $count ->
    [one] { $count } week
    *[other] { $count } weeks
}
relative-duration-months = { $count ->
    [one] { $count } month
    *[other] { $count } months
}
afk = AFK
afk-help =
    <b>AFK — <i>Away from Keyboard</i></b>

    <b>AFK stands for</b> <i>“away from keyboard”</i>. It is basically Internet slang to say that you are away.

    <b>— Commands:</b>
    <b>/afk (reason):</b> Define yourself as away.
    <b>brb (reason):</b> Same as the afk command, but not a command; no need to use <code>/</code>.
    <b>/afk with a photo, GIF or video (up to 30s):</b> Attach the media to /afk or reply to a media message with /afk. Unlocked at 10 invites.
user-now-unavailable = <b>{ $userFirstName }</b> is now unavailable!
afk-media-locked = <b>Your AFK was saved with the text only.</b> AFK with media is unlocked at { $required } invites.
afk-media-video-too-long = <b>Your AFK was saved with the text only.</b> AFK videos must be up to 30 seconds long.
user-unavailable =
    <b><a href='tg://user?id={ $userID }'>{ $userFirstName }</a></b> is <b>unavailable!</b>
    Last seen <code>{ $duration }</code> ago
user-unavailable-reason = <b>Reason:</b> <code>{ $reason }</code>
user-now-available = <b><a href='tg://user?id={ $userID }'>{ $userFirstName }</a></b> is back after <code>{ $duration }</code> away!
config = Settings
config-help =
    <b>Settings:</b>

    This module is designed to be <b>used in groups.</b>
    You must be an administrator to use them.

    <b>— Commands:</b>
    <b>/disable (command):</b> Disables the specified command in the group.
    <b>/enable (command):</b> Reactivates a command that was previously disabled.
    <b>/disableable:</b> Lists all commands that can be disabled.
    <b>/disabled:</b> Shows all commands that are currently disabled.
    <b>/config:</b> Opens a menu with group configuration options.
config-title = Settings
config-subtitle = Here are my settings for this group.
config-medias-title = Medias module
config-medias-subtitle = These settings apply to this group only. They do not affect other groups or private chats.
config-medias-help = To know more about the medias module, use /help in my private chat.
caption-button = Captions:
automatic-button = Auto:
errors-button = Errors:
delete-link-button = Delete links:
state-on = ✅ Enabled
state-off = 🚫 Disabled
menu-caption-desc = Sends the caption along with the downloaded media.
menu-auto-desc = Downloads automatically when a link is detected, no command needed.
menu-errors-desc = Warns the group when a download fails.
menu-delete-link-desc = Deletes the message containing the link after sending the media successfully.
command-enabled = The command <code>{ $command }</code> <b>has been successfully enabled.</b>
command-already-enabled = The command <code>{ $command }</code> <b>is already enabled.</b>
enable-commands-usage =
    Please specify the command you want to enable. To see which commands are currently disabled, use /disabled.

    <b>Usage:</b> <code>/enable (command)</code>
no-disabled-commands = There are no disabled commands <b>in this group.</b>
disabled-commands = <b>Disabled commands:</b>
disableables-commands = <b>Disableable commands:</b>
command-already-disabled = The command <code>{ $command }</code> <b>is already disabled.</b>
command-disabled = The command <code>{ $command }</code> <b>has been successfully disabled.</b>
disable-commands-usage =
    Please specify the command you want to disable. To view the list of disableable commands, use /disableable.

    <b>Usage:</b> <code>/disable (command)</code>
command-not-deactivatable = The <code>{ $command }</code> command <b>cannot be deactivated.</b>
medias = Medias
medias-help =
    <b>Media Downloader</b>

    When sharing links on Telegram, some sites don't display an image or video preview. This module enables Smudge to automatically detect links from supported sites and send the videos and images contained within them.

    <b>Currently supported sites:</b> <i>Bluesky</i>, <i>Facebook</i>, <i>Instagram</i>, <i>Pinterest</i>, <i>Reddit</i>, <i>Threads</i>, <i>TikTok</i>, <i>Twitter/X</i> and <i>Xiaohongshu/Rednote</i>.

    <b>Note:</b>
    This module contains additional settings for groups.
    You can disable automatic downloads and captions in the groups.

    <b>— Commands:</b>
    <b>/dl | /sdl (link):</b> This command is for when you disable automatic downloads in groups.
    <b>/ytdl (link)</b>: Downloads videos from <b>YouTube</b>
    The maximum quality of video downloads is 1080p. You can also download just the audio of the video with this command.
youtube-no-url =
    You need to specify a valid YouTube link to download.
    <b>Example:</b> <code>/ytdl https://youtu.be/dQw4w9WgXcQ</code>
youtube-invalid-url = That YouTube link doesn't exist or it's a private video.
youtube-video-info =
    <b>Title:</b> { $title }
    <b>Uploader:</b> { $author }
    <b>Size:</b> <code>{ $audioSize }</code> (Audio) | <code>{ $videoSize }</code> (Video)
    <b>Duration:</b> { $duration }
youtube-download-video-button = Download video
youtube-download-audio-button = Download audio
video-exceeds-limit =
    This video exceeds the size of { $size ->
        [1572864000] 1,5GB
       *[other] 50 MB
    }, which is my maximum limit.
video-too-large =
    <b>Videos larger than 500 MB cannot be sent due to technical limitations on my server.</b>

    You can change this! <b>Help by donating so I can get a better server</b> and eventually remove this limit.
    <b>See more using the /donate command</b>
video-too-large-with-size =
    <b>The video is { $size } and exceeds the 500 MB maximum limit.</b>
video-too-large-alternative =
    ⬇️ Alternatively, a lower quality version (<i>{ $size }</i>) is available for download.
download-small-variant-button = Download in lower quality
video-too-large-no-alternative =
    <b>Couldn't download the lower quality version.</b>

    Try sending the link again later.
downloading = Downloading...
uploading = Uploading...
youtube-error =
    <b>An error occurred while processing the video, try again later.</b>
    <b>Click below to report the error.</b>
youtube-error-summary = An error occurred while processing the video. Please try again later.
youtube-error-with-id =
    <b>An error occurred while processing the video, try again later.</b>

    <b>Error ID:</b> <code>{ $errorId }</code>
    <b>Click below to report the error.</b>
youtube-error-alert-with-id = An error occurred while processing the video. Error ID: { $errorId }. Use the button in the message to report it.
no-link-provided =
    <b>No link provided or the link is invalid.</b>
    You need to specify a valid link from <b><i>Bluesky</i></b>, <b><i>Facebook</i></b>, <b><i>Instagram</i></b>, <b><i>Pinterest</i></b>, <b><i>Reddit</i></b>, <b><i>Threads</i></b>, <b><i>TikTok</i></b>, <b><i>Twitter/X</i></b> or <i><b>Xiaohongshu/Rednote</i></b> to download the media.
chat-unavailable-alert = I was removed from this group, so I can't send media here anymore.
unsupported-link-title = Unsupported link.
unsupported-link-description = Currently supported sites are Bluesky, Facebook, Instagram, Pinterest, Reddit, Threads, TikTok, Twitter/X, Xiaohongshu/Rednote and YouTube Shorts.
unsupported-link =
    <b>{ unsupported-link-title }</b>
    { unsupported-link-description }
click-to-download-media = Click here to download the media from the link.
no-media-found =
    No media found in the provided link or occurs an error while processing it.
    <b>If the error persists with other links, report it using the button below.</b>
media-unavailable =
    This media is currently unavailable or has been removed.
    <b>If the error persists with other links, report it using the button below.</b>
media-unavailable-private =
    This media is private. I can only download public content.

media-unavailable-geoblocked =
    This video is not available in my server's region, so I can't send it.
    <b>If the error persists with other links, report it using the button below.</b>
media-unavailable-age-restricted =
    This media is age-restricted (+18) and requires signing in to access, so I can't download it.
media-storage-full =
    The server is out of free disk space to download this media right now.
    <b>Please try again later.</b>
media-error =
    An error occurred while downloading the media. Please try again later.

    <b>Click below to report the error.</b>
media-error-summary = An error occurred while downloading the media. Please try again later.
media-error-with-id =
    An error occurred while downloading the media. Please try again later.

    <b>Error ID:</b> <code>{ $errorId }</code>
    <b>Click below to report the error.</b>
media-inline-handler = Media downloader
media-inline-help = Downloads media from certain social networks. Just paste the link after the @.
media-multiple-items =
    <b>*Note:</b> This link contains <b>{ $count }</b> media items.
    To view all media, send the link again in a private chat with me.
open-link = Open in { $service }
misc = Misc
misc-help =
    <b>Miscellaneous</b>

    This module combines some useful commands that don't fit into other specific categories.

    <b>— Commands:</b>
    <b>/weather (city):</b> Displays the current weather of the specified city.
    <b>/jsondump:</b> Dumps the Telegram message object as JSON.
    <b>/tr (source)-(destination) (text):</b> Translates a text from the source language to the specified destination language.
    <i>If you don't specify the source language, Smudge will automatically detect it.</i>

    <b>Note:</b>
    You can translate messages by replying to them with <code>/translate</code>.
    Both <code>/tr</code> and <code>/translate</code> commands work the same way.
translator-no-args-provided =
    You need to specify the text you want to translate or reply to a text message, or a photo with a caption.

    <b>Usage:</b> <code>/tr (?language) (text for translation)</code>
weather-inline-description = Shows the current weather of a specified location.
weather-inline-handler = Weather &lt;location&gt;
weather-no-location-provided =
    You need to specify the location for which you want to know the weather information.

    <b>Example:</b> <code>/weather Belém</code>.
weather-select-location = <b>Select the location where you want to know the Weather:</b>
weather-details =
    <b>{ $localname }</b>:

    Temperature: <code>{ $temperature } °C</code>
    Temperature feels like: <code>{ $temperatureFeelsLike } °C</code>
    Air humidity: <code>{ $relativeHumidity }%</code>
    Wind speed: <code>{ $windSpeed } km/h</code>
slap-hit =
    <b>{ $userName }</b> hits <b>{ $targetName }</b> with { $item ->
        [vodka] a liter of cheap vodka.
        [bat] a baseball bat.
        [shovel] a shovel repeatedly.
        [fish] a dead fish.
        [fryingpan] a hot frying pan.
        [penis] a rubber penis.
        [baguette] a French baguette.
       *[hammer] a hammer.
    }
slap-throw =
    <b>{ $userName }</b> throws { $item ->
        [cliff] <b>{ $targetName }</b> off a cliff.
        [window] <b>{ $targetName }</b> through the window.
        [mud] mud at <b>{ $targetName }</b>.
        [pie] a pie in <b>{ $targetName }</b>'s face.
        *[water] a bucket of ice-cold water at <b>{ $targetName }</b>.
    }
slap-push =
    <b>{ $userName }</b> pushes <b>{ $targetName }</b> { $location ->
        [lava] so they learn to swim in lava.
        [stairs] down the stairs.
        *[street] into the middle of the street.
    }
stickers = Stickers
stealing-sticker = <code>Kanging (Stealing) the sticker...</code>
kang-no-reply-provided = You need to use this command by replying to <i><b>a sticker</b></i>, <i><b>an image</b></i> or <i><b>a video</b></i>.
converting-video-to-sticker = <code>Converting video/gif to video sticker...</code>
sticker-pack-already-exists = <code>Using existing sticker pack...</code>
kang-error =
    <b>An error occurred while processing the sticker, try again later.</b>

    <b>Click below to report the error.</b>
kang-error-summary = An error occurred while processing the sticker. Please try again.
kang-error-with-id =
    <b>An error occurred while processing the sticker, try again later.</b>

    <b>Error ID:</b> <code>{ $errorId }</code>
    <b>Click below to report the error.</b>
kang-error-alert-with-id = An error occurred while processing the sticker. Error ID: { $errorId }. Use the button in the message to report it.
get-sticker-no-reply-provided = You need to use this command by replying to an <b>static (image) or video sticker</b>.
get-sticker-animated-not-supported =
    <b>Animated stickers are not supported.</b>
    You can only convert static stickers to <code>.png</code> files or video stickers to <code>.gif</code> files.
sticker-invalid-media-type = The file you replied to is not valid. You need to reply to an <i><b>sticker</b></i>, <i><b>video</b></i> or <i><b>photo</b></i>.
sticker-stoled =
    Sticker <b>successfully</b> stolen.
    <b>Emoji:</b> { $emoji }
sticker-stoled-button = Check out
stickers-help =
    <b>Stickers</b>

    This module contains some useful functions for you to manage stickers.

    <b>— Commands:</b>
    <b>/kang (emoji):</b> Reply to any sticker to add it to your sticker pack created by me. <b>Works with <i>static, video, and animated</i> stickers.</b>

    <b>/newpack:</b> It works the same way as the <code>/kang</code> command, but creates a new sticker pack when you reply to a sticker.
    <b>/mypacks:</b> Lists all your sticker packs.
    <b>/switch:</b> Changes your default sticker pack.
    <b>/delpack:</b> Deletes one of your sticker packs.

    <b>/getsticker:</b> Reply to a sticker to be able to send it as a <i>.png</i> or <i>.gif</i> file. <b>Only works with <i>static or video</i> stickers.</b>
sticker-max-packs-reached = You have reached the maximum number of sticker packs (<b>{ $maxPacks }</b>). Delete a pack before creating a new one.
sticker-creating-pack = <code>Creating new sticker pack...</code>
sticker-pack-created =
    Sticker pack <code><b>{ $packTitle }</b></code> created successfully!

    This is your pack <b>#{ $packNum }</b>.
sticker-newpack-button = Click here to add it
sticker-no-packs =
    You don't have any sticker packs yet.
     Use <code>/newpack</code> or <code>/kang</code> to steal a sticker and create a sticker pack.
sticker-only-one-pack = You only have one sticker pack. Create more with <code>/newpack</code> to be able to switch between them.
sticker-all-packs-full = All your sticker packs are full (120 stickers). Create a new pack with <code>/newpack</code>.
sticker-pack-full-mark = is full
sticker-private-only = This command only works in the bot's private chat.
sticker-private-start-required = To steal a sticker, <b>you need to</b> start a private chat with me or unblock me.
sticker-private-start-button = Start private chat
sticker-mypacks-header = <b>{ $userName }'s sticker packs</b>
sticker-switch-header = { sticker-mypacks-header }
    Select the pack you want to set as default:
sticker-delpack-header = { sticker-mypacks-header }
    Select the pack you want to <b>delete</b>:
sticker-select-pack = { sticker-mypacks-header }
    Select which pack to add the sticker to:
sticker-default-changed = Default pack changed successfully!
sticker-switch-none-button = None
sticker-pack-deleted = Sticker pack deleted successfully!
sticker-delpack-confirm = Are you sure you want to delete the sticker pack <b>{ $packTitle }</b>?
sticker-delpack-confirm-yes = Yes, delete
sticker-delpack-confirm-no = Cancel
stickers-migration-notice =
    <b>Stickers are being migrated to gotgbot.</b>
    Some sticker commands are temporarily unavailable during the port.
stickers-newpack-title-request =
    <b>Step 1/2:</b> Reply with the title you want for the new sticker pack.
stickers-newpack-emoji-request =
    <b>Step 2/2:</b> Reply with an emoji to represent the sticker in the pack (or type <code>skip</code>).
stickers-newpack-skip-button = Skip
stickers-anonymous-admin = You are sending as an anonymous administrator, and this command doesn't work that way. Disable anonymity and try again.
stickers-newpack-timeout =
    <b>Timed out.</b>
    Send <code>/newpack</code> again when you're ready.
stickers-newpack-canceled =
    <b>Conversation canceled.</b>
    Send <code>/newpack</code> anytime to try again.
stickers-newpack-success =
    <b>Sticker pack created successfully!</b>
    <b>Pack name:</b> <code>{ $packTitle }</code>
    <b>Emoji used for the sticker:</b> { $packEmoji }
stickers-newpack-default-title = SmudgeLord Pack
sticker-kang-expired = This request has expired. Please use /kang again.
sticker-pack-full =
    The sticker pack <b>{ $packName }</b> has reached the limit of <b>{ $stickerCount }</b> stickers.

    Would you like to create a new pack to add this sticker?
sticker-create-new-pack-button = Create new pack
lastfm = Last.FM
lastfm-private-only = This command only works in the bot's private chat.
lastfm-private-start-button = Set username in private
reply-with-lastfm-username =
    <b>Reply to this message with your Last.fm username.</b>
    You can find your username in the <a href='https://www.last.fm/settings/username'>Last.fm settings</a>.
didnt-replied-with-lastfm-username =
    <b>You didn't reply to me with your last.fm username.</b>
    If you still want to set your last.fm username, send /setuser again.
invalid-lastfm-username =
    <b>Invalid last.fm username</b>
    Check that you have correctly typed your last.FM username and try again.
lastfm-username-not-found =
    <b>You haven't set your last.fm username yet.</b>
    Use the command /setuser to set.
lastfm-username-not-found-inline =
    <b>You haven't set your last.fm username yet.</b>
    Click the button below to set your last.fm username in my private chat.
lastfm-inline-description =
    Shows { $lastfmType ->
       [artist] the artist
       [album] the album
      *[track] the track
   } you are listening to or have recently listened to.
lastfm-username-saved = <b>Done</b>, your last.fm username has been saved!
lastfm-error =
    <b>An error seems to have occurred.</b>
    Last.fm might be temporarily unavailable.

    Please try again later.
    <b>Click below to report the error.</b>
lastfm-error-summary = An error occurred while sending your Last.fm status.
lastfm-error-with-id =
    <b>An error occurred while sending your Last.fm status.</b>
    Last.fm might be temporarily unavailable.

    <b>Error ID:</b> <code>{ $errorId }</code>
    <b>Click below to report the error.</b>
no-scrobbled-yet =
    <b>It looks like you haven't scrobbled any tracks on Last.fm yet.</b>

    If you're facing issues with Last.fm, visit last.fm/about/trackmymusic to learn how to connect your account to your music app.
lastfm-playing =
    <b><a href='https://last.fm/user/{ $lastFMUsername }'>{ $firstName }</a></b> { $nowplaying ->
       [true] is listening for the
      *[false] was listening for the
   } { NUMBER($playcount, type: "ordinal") ->
       [1] { $playcount }st
       [2] { $playcount }nd
       [3] { $playcount }rd
       *[other] { $playcount }th
   } time:
lastfm-collage-caption =
    <b>Last.fm Collage</b>
    Type: <code>{ $type }</code> • Period: <code>{ $period }</code>
lastfm-collage-error =
    <b>Could not generate your Last.fm collage right now.</b>
    Please try again in a few moments.
lastfm-collage-error-short = Could not update collage now.
lastfm-collage-generating =
    <b>Creating your Last.fm collage...</b>
    This can take a few seconds.
lastfm-collage-busy =
    Easy there, generate one at a time. Wait for the previous collage to finish before sending the command again.

    This limit is here to keep the bot from getting slow, but you can change that! <b>Please consider donating so I can get a better server</b> and remove this limit in the future.
    <b>See more using the /donate command</b>
lastfm-collage-type-album-aliases = album|albums
lastfm-collage-type-artist-aliases = artist|artists
lastfm-collage-type-track-aliases = track|tracks
lastfm-collage-period-7day-aliases = 7day|7d|1w
lastfm-collage-period-1month-aliases = 1month|1m
lastfm-collage-period-3month-aliases = 3month|3m
lastfm-collage-period-6month-aliases = 6month|6m
lastfm-collage-period-12month-aliases = 12month|12m|1y
lastfm-collage-period-overall-aliases = overall|all
lastfm-collage-period-unit-day-aliases = d|day|days
lastfm-collage-period-unit-week-aliases = w|week|weeks
lastfm-collage-period-unit-month-aliases = m|month|months
lastfm-collage-period-unit-year-aliases = y|year|years
lastfm-help =
    <b>Last.FM Scobbles</b>

    <b>Scrobble</b> is a feature of last.fm that automatically sends information about the music you're listening to to the service.
    <b>To know more <a href='https://www.last.fm/pt/about/trackmymusic'>click here</a></b>.

    <b>— Commands:</b>
    <b>/setuser (lastfm username):</b> Set your last.fm username.
    <b>/lastfm | /lp:</b> Shows the music you are or were listening to.
    <b>/album | /alb:</b>Shows the album you are or were listening to.
    <b>/artist   | /art:</b> Shows the artist you are or were listening to.
    <b>/collage (type) (period) (grid):</b> Generates your top albums/artists/tracks collage.
    <i>Example:</i> <code>/collage artists 1w 4x4</code>
referral = Referrals
referral-help =
    <b>Invite System</b>

    Invite friends to the bot with your personal link to unlock exclusive features, like downloading videos up to 2 GB in full quality.

    <b>/referral | /convites:</b> Shows your personal invite link and your progress.
referral-message =
    <b>🎁 Invite System</b>

    Share your link with friends and unlock exclusive features
referral-invites =
    You've already invited { $count } new users
referral-copy-button = 📋 Copy link
referral-share-button = 📤 Share
referral-panel-failed = Send /start to me in private to get your invite panel.
referral-notification =
    🎉 <b>{ $name }</b> joined the bot via your invite link!

    <b>Progress:</b> { $count }/{ $required }
referral-unlocked-notification =
    🎉 <b>Congratulations!</b> You reached { $required } invites and unlocked up to 2 GB video downloads!
video-too-large-full-quality =
    🎬 Since you've unlocked it, download this video in full quality (<i>{ $size }</i>).

    <b>{ $daily } of { $daily-quota }</b> left today and <b>{ $weekly } of { $weekly-quota }</b> this week.
full-quality-download-button = 🎬 Download in full quality ({ $size })
video-too-large-full-locked =
    🔒 <b>Invite { $required } new people to unlock downloading videos up to 2 GB</b> in full quality.
video-too-large-full-quota =
    ⚠️ <b>You've used up your big video quota</b> ({ $daily-quota } per day, { $weekly-quota } per week).

    Come back tomorrow or download the reduced quality version.
video-too-large-full-failed =
    <b>Couldn't download the video in full quality.</b>

    Try again later.
referral-unlock-button = 🔒 Invite to unlock ({ $count }/{ $required })
