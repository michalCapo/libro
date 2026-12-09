const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs/promises')
const path = require('node:path')
const { capturePageArea } = require('./page-area')

test('captures, scales and clamps the selected area for backend storage', async () => {
  let crop
  const target = {
    capturePage: async () => ({
      getSize: () => ({ width: 300, height: 200 }),
      isEmpty: () => false,
      crop: rect => { crop = rect; return { toPNG: () => Buffer.from('cropped PNG') } },
    }),
  }
  const data = await capturePageArea(target, { x: 100, y: 50, width: 200, height: 100, pixelRatio: 1.5 })
  assert.deepEqual(crop, { x: 150, y: 75, width: 150, height: 125 })
  assert.equal(Buffer.from(data.split(',')[1], 'base64').toString(), 'cropped PNG')
  await assert.rejects(capturePageArea(target, { x: 400, y: 0, width: 10, height: 10, pixelRatio: 1 }))
  await assert.rejects(capturePageArea(target, { x: 0, y: 0, width: NaN, height: 10, pixelRatio: 1 }))
  await assert.rejects(capturePageArea(target, { x: 0, y: 0, width: 10, height: 10 }), /Invalid selected area/)
  await assert.rejects(capturePageArea({ ...target, capturePage: async () => { throw new Error('capture failed') } }, { x: 0, y: 0, width: 10, height: 10, pixelRatio: 1 }), /capture failed/)
})


test('whole-page annotations release their debugger on success and failure', async () => {
  const vm = require('node:vm')
  const source = await fs.readFile(path.join(__dirname, 'page-area.js'), 'utf8')
  const exported = {exports:{}}
  let resized, clip
  const image = {resize: size => { resized = size; return image }, toPNG: () => Buffer.from('full PNG')}
  vm.runInNewContext(source, {Buffer, module:exported, require: name => name === 'electron' ? {nativeImage:{createFromBuffer: () => image}} : require(name)})
  for (const alreadyAttached of [false, true]) for (const oversized of [false, true]) for (const captureFails of [false, true]) {
    let attached = alreadyAttached, attaches = 0, detaches = 0
    const target = {
      isDestroyed: () => false,
      getZoomFactor: () => 1.2,
      debugger: {
        isAttached: () => attached,
        attach: () => { attached = true; attaches++ },
        detach: () => { attached = false; detaches++ },
        sendCommand: async (method, params) => {
          if (method === 'Page.getLayoutMetrics') return {contentSize:{x:0,y:0,width:1440,height:oversized ? 36000 : 3240}}
          if (method === 'Runtime.evaluate') return {result:{value:1.8}}
          assert.equal(method, 'Page.captureScreenshot')
          clip = params.clip
          if (captureFails) throw new Error('capture failed')
          return {data:Buffer.from('PNG').toString('base64')}
        },
      },
    }
    const capture = exported.exports.capturePageArea(target, {fullPage:true})
    if (oversized || captureFails) await assert.rejects(capture, oversized ? /Page exceeds/ : /capture failed/)
    else {
      assert.equal(Buffer.from((await capture).split(',')[1], 'base64').toString(), 'full PNG')
      // 1440 device pixels at ratio 1.8 is 800 CSS pixels, clipped at zoom 1.2.
      assert.deepEqual({...resized}, {width:800, height:1800})
      assert.deepEqual({...clip}, {x:0, y:0, width:960, height:2160, scale:1})
    }
    assert.equal(attached, alreadyAttached)
    assert.equal(attaches, alreadyAttached ? 0 : 1)
    assert.equal(detaches, alreadyAttached ? 0 : 1)
  }
})

test('pasted images are checked for their pixel size before decoding', async () => {
  const vm = require('node:vm')
  const source = await fs.readFile(path.join(__dirname, 'page-area.js'), 'utf8')
  const exported = { exports: {} }
  let decoded = 0
  const nativeImage = { createFromBuffer: () => { decoded++; return { isEmpty: () => false, toPNG: () => Buffer.from('PNG') } } }
  vm.runInNewContext(source, { Buffer, module: exported, require: name => name === 'electron' ? { nativeImage } : require(name) })
  const url = (type, bytes) => 'data:image/' + type + ';base64,' + Buffer.from(bytes).toString('base64')
  const png = (w, h) => { const b = Buffer.alloc(24); b.write('\x89PNG\r\n\x1a\n', 0, 'latin1'); b.write('IHDR', 12, 'latin1'); b.writeUInt32BE(w, 16); b.writeUInt32BE(h, 20); return url('png', b) }
  const gif = (w, h) => { const b = Buffer.alloc(10); b.write('GIF89a', 0, 'latin1'); b.writeUInt16LE(w, 6); b.writeUInt16LE(h, 8); return url('gif', b) }
  const jpeg = (w, h) => url('jpeg', [0xff, 0xd8, 0xff, 0xe0, 0, 4, 0, 0, 0xff, 0xc0, 0, 11, 8, h >> 8, h & 255, w >> 8, w & 255, 3, 0, 0, 0])
  const webp = (w, h) => { const b = Buffer.alloc(30); b.write('RIFF', 0, 'latin1'); b.write('WEBPVP8X', 8, 'latin1'); b.writeUIntLE(w - 1, 24, 3); b.writeUIntLE(h - 1, 27, 3); return url('webp', b) }
  const images = exported.exports.pageToolImages
  assert.equal(images([png(100, 50), gif(10, 10), jpeg(640, 480), webp(300, 200)]).length, 4)
  assert.equal(decoded, 4)
  for (const make of [png, gif, jpeg, webp]) assert.throws(() => images([make(16001, 10)]), /16000 pixels/, make.name)
  assert.throws(() => images([png(6000, 5000)]), /24 megapixels/)
  assert.throws(() => images([png(4000, 6000), png(4000, 6000), png(4000, 6000)]), /64 megapixels together/)
  assert.throws(() => images([url('png', 'not an image')]), /Invalid image attachment/)
  // A JPEG labeled as PNG with fake IHDR bytes in APP2 must never reach the decoder.
  const spoofed = Buffer.alloc(64)
  spoofed.writeUInt16BE(0xffd8, 0); spoofed.writeUInt16BE(0xffe2, 2); spoofed.writeUInt16BE(30, 4)
  spoofed.write('IHDR', 12, 'latin1'); spoofed.writeUInt32BE(1, 16); spoofed.writeUInt32BE(1, 20)
  spoofed.writeUInt16BE(0xffc0, 34); spoofed.writeUInt16BE(17, 36); spoofed[38] = 8
  spoofed.writeUInt16BE(20000, 39); spoofed.writeUInt16BE(20000, 41); spoofed[43] = 3
  assert.throws(() => images([url('png', spoofed)]), /Invalid image attachment/)
  assert.throws(() => images([url('jpeg', spoofed)]), /16000 pixels/)
  assert.equal(decoded, 4, 'refused images are never decoded')
})
