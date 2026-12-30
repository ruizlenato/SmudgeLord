language-name = Español
language-flag = 🇪🇸
language-menu =
    <b>Idioma actual:</b> { language-flag } { language-name }

    <b>Selecciona abajo el idioma que quieres usar en el bot.</b>
language-changed = El idioma se ha cambiado correctamente.
measurement-unit = m
start-button = Iniciar chat.
private-start-retry = Abre un chat privado con el bot, desbloquéalo si hace falta y envía /start. Luego vuelve a intentarlo.
start-message =
    Hola, <b>{ $userFirstName }</b> — Soy <b>{ $botName }</b>, un bot con algunos comandos útiles y divertidos para ti.

    <b>Código fuente:</b> <a href='github.com/ruizlenato/smudgelord'>GitHub</a>
start-message-group =
    Hola, soy <b>{ $botName }</b>
    Tengo muchas funciones geniales. Para saber más, pulsa el botón de abajo e inicia una conversación conmigo.
language-button = Idioma
help-button = ❔ Ayuda
about-button = ℹ️ Acerca de
donation-button = 💵 Donar
donate-message =
    <b>💸 Ayuda a mantener el bot en línea con una donación.</b>
    <i>¡Gracias por considerar apoyar el proyecto!</i>

    <b>— Clave PIX / Correo de PayPal:</b> <code>ruizlenato@proton.me</code>
    <i>Si estás en Brasil, es preferible donar por PIX para evitar comisiones innecesarias de PayPal.</i>

    <b>— Criptomonedas:</b>
    <b>Bitcoin:</b> <code>bc1q8a30tfxkhaklnpw6x4qk7fwctpzs8zf9qxhu59</code>
    <b>Ethereum:</b> <code>0x1336cD6C9e37820e016D007222E2F4110DD3b87f</code>
    <b>Solana:</b> <code>GL2cU5s5qBm8VogVuLYpML9yVK7cbWnJk8HpVbzUYgxx</code>

    Si tienes problemas para copiar alguna dirección, visita el sitio de abajo para copiarla desde allí.
donate-website-button = 🌐 Copiar direcciones desde el sitio
news-channel-button = 📢 Canal
about-your-data-button = Sobre tus datos
back-button = ↩️ Volver
denied-button-alert = Este botón no es para ti.
privacy-policy-button = 🔒 Política de privacidad
privacy-policy-group = Para ver la política de privacidad de SmudgeLord, <b>pulsa el botón de abajo.</b>
loading = <b>Cargando...</b>
error-report =
    <b>{ $summary }</b>

    <b>ID del error:</b> <code>{ $errorId }</code>
    <b>Pulsa abajo para reportar el error.</b>
error-report-alert = { $summary } ID del error: { $errorId }. Usa el botón del mensaje para reportarlo.
error-report-button = 🐞 Reportar error
problem-report-button = Reportar problema
only-groups = Este comando solo se puede usar en grupos.
only-admins = Debes ser administrador del grupo para usar esto.
about-message =
    <b>— SmudgeLord</b>
    SmudgeLord (Smudge The Cat) es un gato que se volvió un meme en Internet. Se hizo famoso por una imagen en la que aparece junto a una mujer gritando enojada.

    <b>- Código fuente:</b> <a href='https://github.com/ruizlenato/SmudgeLord'>GitHub</a>
    <b>- Desarrollador:</b> @ruizlenato
    <i>Este proyecto no tiene ninguna afiliación con Smudge The Cat; solo uso su nombre e imagen porque soy muy fan del gato.</i>

    <b>💸 Ayuda a mantener el bot en línea con una donación.</b>
    — <b>Clave PIX / Correo de PayPal:</b> <code>ruizlenato@proton.me</code>
    <i>Si estás en Brasil, es preferible donar por PIX para evitar comisiones innecesarias de PayPal.</i>

    <b>— Criptomonedas:</b>
    <b>Bitcoin:</b> <code>bc1q8a30tfxkhaklnpw6x4qk7fwctpzs8zf9qxhu59</code>
    <b>Ethereum:</b> <code>0x1336cD6C9e37820e016D007222E2F4110DD3b87f</code>
    <b>Solana:</b> <code>GL2cU5s5qBm8VogVuLYpML9yVK7cbWnJk8HpVbzUYgxx</code>

    Si quieres apoyar de otra forma, por ejemplo con tarjeta, pulsa el botón de abajo para ir al enlace de donación en Ko-Fi.
privacy-policy-private =
    <b>Política de privacidad de SmudgeLord.</b>

    SmudgeLord fue creado con el compromiso de garantizar la transparencia y la confianza de sus usuarios.
    Agradezco tu confianza y me dedico a proteger tu privacidad.

    Esta política de privacidad puede actualizarse, y cualquier cambio se comunicará a través del canal de SmudgeLord — @SmudgeLordChannel.
about-your-data =
    <b>Sobre tus datos.</b>

    <b>1. Recopilación de datos.</b>
    El bot solo recopila información esencial para ofrecer una experiencia personalizada.
    <b>Los datos recopilados incluyen:</b>
    - <b>Tu información de usuario de Telegram:</b> ID de usuario, nombre, idioma y nombre de usuario.
    - <b>Tus ajustes en SmudgeLord:</b> configuraciones que elegiste en el bot, como tu idioma y tu usuario de Last.fm, todo proporcionado por ti mismo.

    <b>2. Uso de los datos.</b>
    Los datos recopilados se utilizan exclusivamente para mejorar la experiencia del usuario y ofrecer un servicio más eficiente.
    - <b>Tu información de usuario de Telegram</b> se usa para identificarte y comunicarse contigo.
    - <b>Tus ajustes en SmudgeLord</b> se usan para integrar y personalizar las funciones del bot.

    <b>3. Compartir datos.</b>
    Los datos recopilados por el bot no se comparten con terceros, salvo cuando lo exija la ley.
    Todos tus datos se almacenan de forma segura.

    <b>Nota:</b> tu información de usuario de Telegram es información pública de la plataforma. No conocemos tus datos "reales".
help-message =
    Aquí están todos mis módulos.
    <b>Para saber más sobre cada módulo, simplemente pulsa su nombre.</b>

    <b>Nota:</b>
    Algunos módulos tienen configuraciones adicionales en grupos.
    Para saber más, envía <code>/config</code> en un grupo donde seas administrador.
relative-duration-seconds = { $count ->
    [one] { $count } segundo
    *[other] { $count } segundos
}
relative-duration-minutes = { $count ->
    [one] { $count } minuto
    *[other] { $count } minutos
}
relative-duration-hours = { $count ->
    [one] { $count } hora
    *[other] { $count } horas
}
relative-duration-days = { $count ->
    [one] { $count } día
    *[other] { $count } días
}
relative-duration-weeks = { $count ->
    [one] { $count } semana
    *[other] { $count } semanas
}
relative-duration-months = { $count ->
    [one] { $count } mes
    *[other] { $count } meses
}
afk = AFK
afk-help =
    <b>AFK — <i>Away from Keyboard</i></b>

    <b>AFK</b> significa <i>«lejos del teclado»</i>. Es una expresión de Internet para avisar que estás ausente.

    <b>— Comandos:</b>
    <b>/afk (motivo):</b> te marca como ausente.
    <b>brb (motivo):</b> igual que el comando afk, pero sin necesidad de usar <code>/</code>.
    <b>/afk con foto, GIF o video (hasta 30 s):</b> adjunta el archivo a /afk o responde a un mensaje con multimedia usando /afk. Se desbloquea con 10 invitaciones.
user-now-unavailable = <b>{ $userFirstName }</b> ahora está ausente.
afk-media-locked = <b>Tu AFK se guardó solo con texto.</b> El AFK con multimedia se desbloquea con { $required } invitaciones.
afk-media-video-too-long = <b>Tu AFK se guardó solo con texto.</b> Los videos de AFK deben durar hasta 30 segundos.
user-unavailable =
    <b><a href='tg://user?id={ $userID }'>{ $userFirstName }</a></b> está <b>ausente.</b>
    Visto por última vez hace <code>{ $duration }</code>.
user-unavailable-reason = <b>Motivo:</b> <code>{ $reason }</code>
user-now-available = <b><a href='tg://user?id={ $userID }'>{ $userFirstName }</a></b> volvió después de <code>{ $duration }</code> de ausencia.
config = Configuración
config-help =
    <b>Configuración:</b>

    Este módulo está pensado para <b>usarse en grupos.</b>
    Debes ser administrador para utilizarlo.

    <b>— Comandos:</b>
    <b>/disable (comando):</b> desactiva el comando especificado en el grupo.
    <b>/enable (comando):</b> vuelve a activar un comando previamente desactivado.
    <b>/disableable:</b> lista todos los comandos que se pueden desactivar.
    <b>/disabled:</b> muestra todos los comandos actualmente desactivados.
    <b>/config:</b> abre un menú con las opciones de configuración del grupo.
config-title = Configuración
config-subtitle = Aquí está mi configuración para este grupo.
config-medias-title = Módulo de multimedia
config-medias-subtitle = Estos ajustes aplican solo a este grupo. No afectan a otros grupos ni a chats privados.
config-medias-help = Para saber más sobre el módulo de multimedia, usa /help en mi chat privado.
caption-button = Descripciones:
automatic-button = Automático:
errors-button = Errores:
delete-link-button = Eliminar enlaces:
state-on = ✅ Activado
state-off = 🚫 Desactivado
menu-caption-desc = Envía la descripción junto con el archivo descargado.
menu-auto-desc = Descarga automáticamente al detectar un enlace, sin necesidad de comandos.
menu-errors-desc = Avisa al grupo cuando falla una descarga.
menu-delete-link-desc = Elimina el mensaje con el enlace después de enviar la multimedia correctamente.
command-enabled = El comando <code>{ $command }</code> <b>se activó correctamente.</b>
command-already-enabled = El comando <code>{ $command }</code> <b>ya está activado.</b>
enable-commands-usage =
    Especifica el comando que deseas activar. Para ver los comandos actualmente desactivados, usa /disabled.

    <b>Uso:</b> <code>/enable (comando)</code>
no-disabled-commands = No hay comandos desactivados <b>en este grupo.</b>
disabled-commands = <b>Comandos desactivados:</b>
disableables-commands = <b>Comandos desactivables:</b>
command-already-disabled = El comando <code>{ $command }</code> <b>ya está desactivado.</b>
command-disabled = El comando <code>{ $command }</code> <b>se desactivó correctamente.</b>
disable-commands-usage =
    Especifica el comando que deseas desactivar. Para ver la lista de comandos desactivables, usa /disableable.

    <b>Uso:</b> <code>/disable (comando)</code>
command-not-deactivatable = El comando <code>{ $command }</code> <b>no se puede desactivar.</b>
medias = Multimedia
medias-help =
    <b>Descargador de multimedia</b>

    Al compartir enlaces en Telegram, algunos sitios no muestran vista previa de imagen o video. Este módulo permite que Smudge detecte automáticamente enlaces de sitios compatibles y envíe los videos e imágenes que contienen.

    <b>Sitios compatibles actualmente:</b> <i>Bluesky</i>, <i>Facebook</i>, <i>Instagram</i>, <i>Pinterest</i>, <i>Reddit</i>, <i>Threads</i>, <i>TikTok</i>, <i>Twitter/X</i> y <i>Xiaohongshu/Rednote</i>.

    <b>Nota:</b>
    Este módulo tiene configuraciones adicionales para grupos.
    Puedes desactivar las descargas automáticas y las descripciones en los grupos.

    <b>— Comandos:</b>
    <b>/dl | /sdl (enlace):</b> comando para cuando desactivas las descargas automáticas en grupos.
    <b>/ytdl (enlace)</b>: descarga videos de <b>YouTube</b>.
    La calidad máxima de video es 1080p. También puedes descargar solo el audio del video con este comando.
youtube-no-url =
    Debes indicar un enlace válido de YouTube para descargar.
    <b>Ejemplo:</b> <code>/ytdl https://youtu.be/dQw4w9WgXcQ</code>
youtube-invalid-url = Ese enlace de YouTube no existe o es un video privado.
youtube-video-info =
    <b>Título:</b> { $title }
    <b>Autor:</b> { $author }
    <b>Tamaño:</b> <code>{ $audioSize }</code> (Audio) | <code>{ $videoSize }</code> (Video)
    <b>Duración:</b> { $duration }
youtube-download-video-button = Descargar video
youtube-download-audio-button = Descargar audio
video-exceeds-limit =
    Este video supera el límite de { $size ->
        [1572864000] 1,5 GB
       *[other] 50 MB
    }, que es mi máximo permitido.
video-too-large =
    <b>Los videos de más de 500 MB no se pueden enviar por limitaciones técnicas de mi servidor.</b>

    ¡Puedes cambiar esto! <b>Ayuda con una donación para que pueda conseguir un mejor servidor</b> y eliminar este límite en el futuro.
    <b>Más información con el comando /donate</b>
video-too-large-with-size =
    <b>El video pesa { $size } y supera el límite máximo de 500 MB.</b>
video-too-large-alternative =
    ⬇️ También está disponible una versión en menor calidad (<i>{ $size }</i>) para descargar.
download-small-variant-button = Descargar en menor calidad
video-too-large-no-alternative =
    <b>No se pudo descargar la versión en menor calidad.</b>

    Intenta enviar el enlace más tarde.
downloading = Descargando...
uploading = Subiendo...
youtube-error =
    <b>Ocurrió un error al procesar el video, intenta más tarde.</b>
    <b>Pulsa abajo para reportar el error.</b>
youtube-error-summary = Ocurrió un error al procesar el video. Intenta más tarde.
youtube-error-with-id =
    <b>Ocurrió un error al procesar el video, intenta más tarde.</b>

    <b>ID del error:</b> <code>{ $errorId }</code>
    <b>Pulsa abajo para reportar el error.</b>
youtube-error-alert-with-id = Ocurrió un error al procesar el video. ID del error: { $errorId }. Usa el botón del mensaje para reportarlo.
no-link-provided =
    <b>No se proporcionó un enlace o el enlace no es válido.</b>
    Indica un enlace válido de <b><i>Bluesky</i></b>, <b><i>Facebook</i></b>, <b><i>Instagram</i></b>, <b><i>Pinterest</i></b>, <b><i>Reddit</i></b>, <b><i>Threads</i></b>, <b><i>TikTok</i></b>, <b><i>Twitter/X</i></b> o <i><b>Xiaohongshu/Rednote</b></i> para descargar la multimedia.
chat-unavailable-alert = Me eliminaron de este grupo, así que ya no puedo enviar archivos aquí.
unsupported-link-title = Enlace no compatible.
unsupported-link-description = Actualmente los sitios compatibles son Bluesky, Facebook, Instagram, Pinterest, Reddit, Threads, TikTok, Twitter/X, Xiaohongshu/Rednote y YouTube Shorts.
unsupported-link =
    <b>{ unsupported-link-title }</b>
    { unsupported-link-description }
click-to-download-media = Pulsa aquí para descargar la multimedia del enlace.
no-media-found =
    No se encontró multimedia en el enlace proporcionado u ocurrió un error al procesarlo.
    <b>Si el error persiste con otros enlaces, repórtalo con el botón de abajo.</b>
media-unavailable =
    Este contenido no está disponible en este momento o fue eliminado.
    <b>Si el error persiste con otros enlaces, repórtalo con el botón de abajo.</b>
media-unavailable-private =
    Este contenido es privado. Solo puedo descargar contenido público.

media-unavailable-geoblocked =
    Este video no está disponible en la región de mi servidor, por eso no puedo enviarlo.
    <b>Si el error persiste con otros enlaces, repórtalo con el botón de abajo.</b>
media-unavailable-age-restricted =
    Este contenido tiene restricción de edad (+18) y requiere iniciar sesión para acceder, por eso no puedo descargarlo.
media-storage-full =
    El servidor no tiene espacio libre en disco para descargar este archivo ahora mismo.
    <b>Intenta más tarde.</b>
media-error =
    Ocurrió un error al descargar la multimedia. Intenta más tarde.

    <b>Pulsa abajo para reportar el error.</b>
media-error-summary = Ocurrió un error al descargar la multimedia. Intenta más tarde.
media-error-with-id =
    Ocurrió un error al descargar la multimedia. Intenta más tarde.

    <b>ID del error:</b> <code>{ $errorId }</code>
    <b>Pulsa abajo para reportar el error.</b>
media-inline-handler = Descargador de multimedia
media-inline-help = Descarga multimedia de algunas redes sociales. Solo pega el enlace después de @.
media-multiple-items =
    <b>*Nota:</b> Este enlace contiene { $count ->
        [one] <b>{ $count }</b> archivo multimedia.
        *[other] <b>{ $count }</b> archivos multimedia.
    }
    Para ver todo el contenido, envía el enlace de nuevo en un chat privado conmigo.
open-link = Abrir en { $service }
misc = Varios
misc-help =
    <b>Varios</b>

    Este módulo reúne comandos útiles que no encajan en otras categorías específicas.

    <b>— Comandos:</b>
    <b>/weather (ciudad):</b> muestra el clima actual de la ciudad indicada.
    <b>/jsondump:</b> muestra el objeto del mensaje de Telegram en formato JSON.
    <b>/tr (origen)-(destino) (texto):</b> traduce un texto del idioma de origen al idioma de destino indicado.
    <i>Si no indicas el idioma de origen, Smudge lo detectará automáticamente.</i>

    <b>Nota:</b>
    Puedes traducir mensajes respondiéndoles con <code>/translate</code>.
    Tanto <code>/tr</code> como <code>/translate</code> funcionan de la misma manera.
translator-no-args-provided =
    Debes indicar el texto que deseas traducir, responder a un mensaje de texto o a una foto con descripción.

    <b>Uso:</b> <code>/tr (?idioma) (texto a traducir)</code>
weather-inline-description = Muestra el clima actual de una ubicación específica.
weather-inline-handler = Clima &lt;ubicación&gt;
weather-no-location-provided =
    Debes indicar la ubicación de la que quieres consultar el clima.

    <b>Ejemplo:</b> <code>/weather Ciudad de México</code>.
weather-select-location = <b>Selecciona la ubicación para consultar el clima:</b>
weather-details =
    <b>{ $localname }</b>:

    Temperatura: <code>{ $temperature } °C</code>
    Sensación térmica: <code>{ $temperatureFeelsLike } °C</code>
    Humedad: <code>{ $relativeHumidity }%</code>
    Velocidad del viento: <code>{ $windSpeed } km/h</code>
slap-hit =
    <b>{ $userName }</b> golpea a <b>{ $targetName }</b> con { $item ->
        [vodka] un litro de vodka barato.
        [bat] un bate de béisbol.
        [shovel] una pala repetidamente.
        [fish] un pescado muerto.
        [fryingpan] un sartén caliente.
        [penis] un pene de goma.
        [baguette] una baguette francesa.
       *[hammer] un martillo.
    }
slap-throw =
    <b>{ $userName }</b> { $item ->
        [cliff] arroja a <b>{ $targetName }</b> por un acantilado.
        [window] lanza a <b>{ $targetName }</b> por la ventana.
        [mud] le tira lodo a <b>{ $targetName }</b>.
        [pie] le lanza un pastel en la cara a <b>{ $targetName }</b>.
        *[water] le echa una cubeta de agua helada a <b>{ $targetName }</b>.
    }
slap-push =
    <b>{ $userName }</b> empuja a <b>{ $targetName }</b> { $location ->
        [lava] para que aprenda a nadar en lava.
        [stairs] escaleras abajo.
        *[street] en medio de la calle.
    }
stickers = Stickers
stealing-sticker = <code>Robando el sticker...</code>
kang-no-reply-provided = Debes usar este comando respondiendo a <i><b>un sticker</b></i>, <i><b>una imagen</b></i> o <i><b>un video</b></i>.
converting-video-to-sticker = <code>Convirtiendo video/GIF a sticker de video...</code>
sticker-pack-already-exists = <code>Usando un paquete de stickers existente...</code>
kang-error =
    <b>Ocurrió un error al procesar el sticker, intenta más tarde.</b>

    <b>Pulsa abajo para reportar el error.</b>
kang-error-summary = Ocurrió un error al procesar el sticker. Intenta de nuevo.
kang-error-with-id =
    <b>Ocurrió un error al procesar el sticker, intenta más tarde.</b>

    <b>ID del error:</b> <code>{ $errorId }</code>
    <b>Pulsa abajo para reportar el error.</b>
kang-error-alert-with-id = Ocurrió un error al procesar el sticker. ID del error: { $errorId }. Usa el botón del mensaje para reportarlo.
get-sticker-no-reply-provided = Debes usar este comando respondiendo a un <b>sticker estático (imagen) o de video</b>.
get-sticker-animated-not-supported =
    <b>Los stickers animados no son compatibles.</b>
    Solo puedes convertir stickers estáticos a archivos <code>.png</code> o stickers de video a archivos <code>.gif</code>.
sticker-invalid-media-type = El archivo al que respondiste no es válido. Debes responder a un <i><b>sticker</b></i>, <i><b>video</b></i> o <i><b>foto</b></i>.
sticker-stoled =
    Sticker robado <b>correctamente</b>.
    <b>Emoji:</b> { $emoji }
sticker-stoled-button = Ver
stickers-help =
    <b>Stickers</b>

    Este módulo contiene funciones útiles para gestionar stickers.

    <b>— Comandos:</b>
    <b>/kang (emoji):</b> responde a cualquier sticker para agregarlo a tu paquete creado por mí. <b>Funciona con stickers <i>estáticos, de video y animados</i>.</b>

    <b>/newpack:</b> funciona igual que <code>/kang</code>, pero crea un paquete nuevo al responder a un sticker.
    <b>/mypacks:</b> lista todos tus paquetes de stickers.
    <b>/switch:</b> cambia tu paquete de stickers predeterminado.
    <b>/delpack:</b> elimina uno de tus paquetes de stickers.

    <b>/getsticker:</b> responde a un sticker para enviártelo como archivo <i>.png</i> o <i>.gif</i>. <b>Solo funciona con stickers <i>estáticos o de video</i>.</b>
sticker-max-packs-reached = Alcanzaste el número máximo de paquetes de stickers (<b>{ $maxPacks }</b>). Elimina un paquete antes de crear uno nuevo.
sticker-creating-pack = <code>Creando nuevo paquete de stickers...</code>
sticker-pack-created =
    ¡Paquete de stickers <code><b>{ $packTitle }</b></code> creado correctamente!

    Este es tu paquete <b>#{ $packNum }</b>.
sticker-newpack-button = Pulsa aquí para agregarlo
sticker-no-packs =
    Aún no tienes ningún paquete de stickers.
    Usa <code>/newpack</code> o <code>/kang</code> para robar un sticker y crear un paquete.
sticker-only-one-pack = Solo tienes un paquete de stickers. Crea más con <code>/newpack</code> para poder cambiar entre ellos.
sticker-all-packs-full = Todos tus paquetes de stickers están llenos (120 stickers). Crea un paquete nuevo con <code>/newpack</code>.
sticker-pack-full-mark = está lleno
sticker-private-only = Este comando solo funciona en el chat privado del bot.
sticker-private-start-required = Para robar un sticker, <b>necesitas</b> iniciar un chat privado conmigo o desbloquearme.
sticker-private-start-button = Iniciar chat privado
sticker-mypacks-header = <b>Paquetes de stickers de { $userName }</b>
sticker-switch-header = { sticker-mypacks-header }
    Selecciona el paquete que quieres usar como predeterminado:
sticker-delpack-header = { sticker-mypacks-header }
    Selecciona el paquete que quieres <b>eliminar</b>:
sticker-select-pack = { sticker-mypacks-header }
    Selecciona a qué paquete agregar el sticker:
sticker-default-changed = ¡Paquete predeterminado cambiado correctamente!
sticker-switch-none-button = Ninguno
sticker-pack-deleted = ¡Paquete de stickers eliminado correctamente!
sticker-delpack-confirm = ¿Seguro que quieres eliminar el paquete de stickers <b>{ $packTitle }</b>?
sticker-delpack-confirm-yes = Sí, eliminar
sticker-delpack-confirm-no = Cancelar
stickers-migration-notice =
    <b>Los stickers se están migrando a gotgbot.</b>
    Algunos comandos no están disponibles temporalmente durante la migración.
stickers-newpack-title-request =
    <b>Paso 1/2:</b> responde con el nombre que quieres para el nuevo paquete de stickers.
stickers-newpack-emoji-request =
    <b>Paso 2/2:</b> responde con un emoji para representar el sticker en el paquete (o escribe <code>omitir</code>).
stickers-newpack-skip-button = Omitir
stickers-anonymous-admin = Estás escribiendo como administrador anónimo y este comando no funciona así. Desactiva el anonimato e intenta de nuevo.
stickers-newpack-timeout =
    <b>Se acabó el tiempo.</b>
    Envía <code>/newpack</code> de nuevo cuando estés listo.
stickers-newpack-canceled =
    <b>Conversación cancelada.</b>
    Envía <code>/newpack</code> en cualquier momento para intentar de nuevo.
stickers-newpack-success =
    <b>¡Paquete de stickers creado correctamente!</b>
    <b>Nombre del paquete:</b> <code>{ $packTitle }</code>
    <b>Emoji usado para el sticker:</b> { $packEmoji }
stickers-newpack-default-title = Paquete SmudgeLord
sticker-kang-expired = Esta solicitud expiró. Por favor, usa /kang de nuevo.
sticker-pack-full =
    El paquete de stickers <b>{ $packName }</b> alcanzó el límite de <b>{ $stickerCount }</b> stickers.

    ¿Quieres crear un paquete nuevo para agregar este sticker?
sticker-create-new-pack-button = Crear paquete nuevo
lastfm = Last.FM
lastfm-private-only = Este comando solo funciona en el chat privado del bot.
lastfm-private-start-button = Configurar usuario en privado
reply-with-lastfm-username =
    <b>Responde a este mensaje con tu nombre de usuario de Last.fm.</b>
    Puedes encontrarlo en la <a href='https://www.last.fm/settings/username'>configuración de Last.fm</a>.
didnt-replied-with-lastfm-username =
    <b>No me respondiste con tu nombre de usuario de Last.fm.</b>
    Si todavía quieres configurarlo, envía /setuser de nuevo.
invalid-lastfm-username =
    <b>Usuario de Last.fm no válido</b>
    Verifica que hayas escrito correctamente tu nombre de usuario de Last.fm e intenta de nuevo.
lastfm-username-not-found =
    <b>Aún no has configurado tu nombre de usuario de Last.fm.</b>
    Usa el comando /setuser para configurarlo.
lastfm-username-not-found-inline =
    <b>Aún no has configurado tu nombre de usuario de Last.fm.</b>
    Pulsa el botón de abajo para configurarlo en mi chat privado.
lastfm-inline-description =
    Muestra { $lastfmType ->
       [artist] el artista
       [album] el álbum
      *[track] la canción
   } que estás escuchando o escuchaste recientemente.
lastfm-username-saved = <b>Listo</b>, ¡tu nombre de usuario de Last.fm fue guardado!
lastfm-error =
    <b>Parece que ocurrió un error.</b>
    Es posible que Last.fm no esté disponible temporalmente.

    Intenta más tarde.
    <b>Pulsa abajo para reportar el error.</b>
lastfm-error-summary = Ocurrió un error al enviar tu estado de Last.fm.
lastfm-error-with-id =
    <b>Ocurrió un error al enviar tu estado de Last.fm.</b>
    Es posible que Last.fm no esté disponible temporalmente.

    <b>ID del error:</b> <code>{ $errorId }</code>
    <b>Pulsa abajo para reportar el error.</b>
no-scrobbled-yet =
    <b>Parece que aún no has hecho scrobble de ninguna canción en Last.fm.</b>

    Si tienes problemas con Last.fm, visita last.fm/about/trackmymusic para aprender cómo conectar tu cuenta a tu app de música.
lastfm-playing =
    <b><a href='https://last.fm/user/{ $lastFMUsername }'>{ $firstName }</a></b> { $nowplaying ->
       [true] está escuchando
      *[false] estaba escuchando
   } por <b>{ $playcount }ª vez</b>:
lastfm-collage-caption =
    <b>Collage de Last.fm</b>
    Tipo: <code>{ $type }</code> • Periodo: <code>{ $period }</code>
lastfm-collage-error =
    <b>No se pudo generar tu collage de Last.fm ahora mismo.</b>
    Intenta de nuevo en unos instantes.
lastfm-collage-error-short = No se pudo actualizar el collage ahora.
lastfm-collage-generating =
    <b>Creando tu collage de Last.fm...</b>
    Esto puede tardar unos segundos.
lastfm-collage-busy =
    Tranquilo, genera uno a la vez. Espera a que termine el collage anterior antes de enviar el comando de nuevo.

    Este límite es para evitar que el bot se vuelva lento, ¡pero puedes cambiarlo! <b>Considera hacer una donación para que pueda conseguir un mejor servidor</b> y eliminar este límite en el futuro.
    <b>Más información con el comando /donate</b>
lastfm-collage-type-album-aliases = album|álbum|albums|álbumes|disco|discos
lastfm-collage-type-artist-aliases = artista|artistas
lastfm-collage-type-track-aliases = tema|temas|cancion|canción|canciones|pista|pistas
lastfm-collage-period-7day-aliases = 7dias|7días|7d|1sem|1semana
lastfm-collage-period-1month-aliases = 1mes|1m
lastfm-collage-period-3month-aliases = 3meses|3m
lastfm-collage-period-6month-aliases = 6meses|6m
lastfm-collage-period-12month-aliases = 12meses|1año|1ano|1a
lastfm-collage-period-overall-aliases = todo|total|general|siempre
lastfm-collage-period-unit-day-aliases = d|dia|día|dias|días
lastfm-collage-period-unit-week-aliases = s|sem|semana|semanas
lastfm-collage-period-unit-month-aliases = m|mes|meses
lastfm-collage-period-unit-year-aliases = a|ano|año|anos|años
lastfm-help =
    <b>Scrobbles de Last.FM</b>

    <b>Scrobble</b> es una función de Last.fm que envía automáticamente al servicio información sobre la música que escuchas.
    <b>Para saber más, <a href='https://www.last.fm/es/about/trackmymusic'>pulsa aquí</a></b>.

    <b>— Comandos:</b>
    <b>/setuser (usuario de Last.fm):</b> configura tu nombre de usuario de Last.fm.
    <b>/lastfm | /lp:</b> muestra la música que estás escuchando o escuchaste recientemente.
    <b>/album | /alb:</b> muestra el álbum que estás escuchando o escuchaste recientemente.
    <b>/artist   | /art:</b> muestra el artista que estás escuchando o escuchaste recientemente.
    <b>/collage (tipo) (periodo) (cuadrícula):</b> genera tu collage de álbumes, artistas o canciones principales.
    <i>Ejemplo:</i> <code>/collage artistas 1sem 4x4</code>
referral = Invitaciones
referral-help =
    <b>Sistema de invitaciones</b>

    Invita amigos al bot con tu enlace personal para desbloquear funciones exclusivas, como descargar videos de hasta 2 GB en calidad completa.

    <b>/referral | /convites:</b> muestra tu enlace de invitación y tu progreso.
referral-message =
    <b>🎁 Sistema de invitaciones</b>

    Comparte tu enlace con tus amigos y desbloquea funciones exclusivas
referral-invites =
    Ya has invitado a { $count ->
        [one] { $count } usuario nuevo
        *[other] { $count } usuarios nuevos
    }
referral-copy-button = 📋 Copiar enlace
referral-share-button = 📤 Compartir
referral-panel-failed = Envíame /start en privado para recibir tu panel de invitaciones.
referral-notification =
    🎉 <b>{ $name }</b> se unió al bot usando tu enlace de invitación.

    <b>Progreso:</b> { $count }/{ $required }
referral-unlocked-notification =
    🎉 <b>¡Felicidades!</b> Alcanzaste { $required } invitaciones y desbloqueaste descargas de videos de hasta 2 GB.
video-too-large-full-quality =
    🎬 Como ya lo desbloqueaste, descarga este video en calidad completa (<i>{ $size }</i>).

    Te quedan <b>{ $daily } de { $daily-quota }</b> hoy y <b>{ $weekly } de { $weekly-quota }</b> esta semana.
full-quality-download-button = 🎬 Descargar en calidad completa ({ $size })
video-too-large-full-locked =
    🔒 <b>Invita a { $required } personas nuevas para desbloquear descargas de videos de hasta 2 GB</b> en calidad completa.
video-too-large-full-quota =
    ⚠️ <b>Ya usaste tu cuota de videos grandes</b> ({ $daily-quota } por día, { $weekly-quota } por semana).

    Vuelve mañana o descarga la versión en menor calidad.
video-too-large-full-failed =
    <b>No se pudo descargar el video en calidad completa.</b>

    Intenta más tarde.
referral-unlock-button = 🔒 Invitar para desbloquear ({ $count }/{ $required })
