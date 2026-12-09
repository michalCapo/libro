async function capturePageArea(target, area) {
  let png
  if (area?.viewport === true) {
    const image = await target.capturePage()
    if (image.isEmpty()) throw new Error('The page picture is empty')
    png = image.toPNG()
  } else if (area?.fullPage === true) {
    const ownsDebugger = !target.debugger.isAttached()
    if (ownsDebugger) target.debugger.attach('1.3')
    try {
      // contentSize is in device pixels and the clip in zoomed CSS pixels;
      // cssContentSize is rounded, so derive both from devicePixelRatio.
      const {contentSize: content} = await target.debugger.sendCommand('Page.getLayoutMetrics')
      const {result: {value: ratio}} = await target.debugger.sendCommand('Runtime.evaluate', {expression:'devicePixelRatio', returnByValue:true})
      if (!Number.isFinite(ratio) || ratio <= 0) throw new Error('Invalid page pixel ratio')
      const width = Math.round(content.width / ratio), height = Math.round(content.height / ratio)
      if (width <= 0 || height <= 0 || width * height > 24000000 || width > 16000 || height > 16000) {
        throw new Error('Page exceeds 24 megapixels or 16000 pixels per side; select a smaller area')
      }
      const zoom = target.getZoomFactor() / ratio
      const clip = {x:content.x * zoom, y:content.y * zoom, width:content.width * zoom, height:content.height * zoom, scale:1}
      const result = await target.debugger.sendCommand('Page.captureScreenshot', {format:'png', captureBeyondViewport:true, clip})
      const image = require('electron').nativeImage.createFromBuffer(Buffer.from(result.data, 'base64'))
      png = image.resize({width, height}).toPNG({scaleFactor:1})
    } finally {
      if (ownsDebugger && !target.isDestroyed() && target.debugger.isAttached()) target.debugger.detach()
    }
  } else {
    if (!area || !['x', 'y', 'width', 'height', 'pixelRatio'].every(key => Number.isFinite(area[key])) || area.width <= 0 || area.height <= 0 || area.pixelRatio <= 0) {
      throw new Error('Invalid selected area')
    }
    // The capture is in device pixels: CSS pixels times the page's
    // devicePixelRatio, which covers both page zoom and display scaling.
    const image = await target.capturePage()
    const size = image.getSize()
    const scale = area.pixelRatio
    const x = Math.max(0, Math.round(area.x * scale))
    const y = Math.max(0, Math.round(area.y * scale))
    const right = Math.min(size.width, Math.round((area.x + area.width) * scale))
    const bottom = Math.min(size.height, Math.round((area.y + area.height) * scale))
    if (right <= x || bottom <= y || image.isEmpty()) throw new Error('Selected area is outside the page')
    png = image.crop({ x, y, width: right - x, height: bottom - y }).toPNG()
  }
  return 'data:image/png;base64,' + png.toString('base64')
}

// imageSize detects the image format from its magic bytes and reads its pixel
// size from the header, so a small file or spoofed MIME type that decodes to a
// huge picture is refused before it reaches the native decoder.
function detectImageFormat(data) {
  if (data.length >= 24 && data.compare(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), 0, 8, 0, 8) === 0) return 'png'
  if (data.length >= 10 && (data.toString('latin1', 0, 6) === 'GIF87a' || data.toString('latin1', 0, 6) === 'GIF89a')) return 'gif'
  if (data.length >= 30 && data.toString('latin1', 0, 4) === 'RIFF' && data.toString('latin1', 8, 12) === 'WEBP') return 'webp'
  if (data.length >= 4 && data[0] === 0xff && data[1] === 0xd8) return 'jpeg'
  return ''
}

function imageSize(data, claimedType) {
  const type = detectImageFormat(data)
  if (!type || (claimedType && type !== claimedType)) return null
  const u16be = at => data.readUInt16BE(at), u16le = at => data.readUInt16LE(at)
  if (type === 'png' && data.toString('latin1', 12, 16) === 'IHDR') return { width: data.readUInt32BE(16), height: data.readUInt32BE(20) }
  if (type === 'gif') return { width: u16le(6), height: u16le(8) }
  if (type === 'webp') {
    const chunk = data.toString('latin1', 12, 16)
    if (chunk === 'VP8 ' && data[23] === 0x9d && data[24] === 0x01 && data[25] === 0x2a) return { width: u16le(26) & 0x3fff, height: u16le(28) & 0x3fff }
    if (chunk === 'VP8L' && data[20] === 0x2f) { const bits = data.readUInt32LE(21); return { width: (bits & 0x3fff) + 1, height: ((bits >>> 14) & 0x3fff) + 1 } }
    if (chunk === 'VP8X') return { width: data.readUIntLE(24, 3) + 1, height: data.readUIntLE(27, 3) + 1 }
  }
  if (type === 'jpeg') {
    // Walk the segments to the frame header (SOF0–SOF15 except DHT, JPG and DAC).
    for (let at = 2; at + 2 <= data.length;) {
      if (data[at] !== 0xff) break
      while (at < data.length && data[at] === 0xff) at++
      if (at >= data.length) break
      const marker = data[at++]
      if (marker === 0xd9 || marker === 0xda) break
      if (marker === 0x01 || (marker >= 0xd0 && marker <= 0xd8)) continue
      if (at + 2 > data.length) break
      const length = u16be(at)
      if (length < 2 || at + length > data.length) break
      if (marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker)) {
        if (length < 7) break
        return { width: u16be(at + 5), height: u16be(at + 3) }
      }
      at += length
    }
  }
  return null
}

const maxImageSide = 16000, maxImagePixels = 24000000, maxImagesPixels = 64000000

function pageToolImages(images) {
  if (!Array.isArray(images) || images.length > 8) throw new Error('Invalid image attachments')
  let pixels = 0
  const decoded = images.map(data => {
    const match = typeof data === 'string' && data.length <= 14 * 1024 * 1024 && /^data:image\/(png|jpeg|gif|webp);base64,/.exec(data)
    if (!match) throw new Error('Invalid image attachment')
    const buffer = Buffer.from(data.slice(match[0].length), 'base64')
    const size = imageSize(buffer, match[1])
    if (!size || !size.width || !size.height) throw new Error('Invalid image attachment')
    if (size.width > maxImageSide || size.height > maxImageSide || size.width * size.height > maxImagePixels) throw new Error('Image exceeds 24 megapixels or 16000 pixels per side')
    pixels += size.width * size.height
    if (pixels > maxImagesPixels) throw new Error('Images exceed 64 megapixels together')
    return buffer
  })
  return decoded.map(buffer => {
    const image = require('electron').nativeImage.createFromBuffer(buffer)
    if (image.isEmpty()) throw new Error('Invalid image attachment')
    if (typeof image.getSize === 'function') {
      const actual = image.getSize()
      if (!actual || actual.width <= 0 || actual.height <= 0 || actual.width > maxImageSide || actual.height > maxImageSide || actual.width * actual.height > maxImagePixels) {
        throw new Error('Image exceeds 24 megapixels or 16000 pixels per side')
      }
    }
    return 'data:image/png;base64,' + image.toPNG().toString('base64')
  })
}

module.exports = { capturePageArea, pageToolImages }
