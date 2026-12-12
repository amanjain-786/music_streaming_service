# DRM: what Spotify and Netflix do that we don't

Phase 3b encrypts every chunk with AES-128 and gives the key only to logged-in users. That stops casual downloading. It is **not DRM**, though, and the difference matters. This doc explains what real DRM is, how it works step by step, why even it can be beaten, and why a personal project can't use it.

---

## 1. The problem nobody can fully solve

To play a song, a device must eventually turn the encrypted data into sound. So **the device that plays the music must be able to decrypt it.** If the person holding the device can control every part of it, they can capture the music at whatever point it's decrypted.

Every content-protection system is an answer to one question:

> **Where does decryption happen, and how hard is it for the device's owner to look inside that place?**

| Where the key and decrypted audio live | Who can get at them | Example |
|---|---|---|
| In JavaScript memory | anyone with DevTools | **our AES-128 HLS**, EME ClearKey |
| In an obfuscated binary inside the browser | skilled reverse engineers | Widevine **L3**, desktop Chrome/Firefox |
| In a hardware secure enclave, separate from the OS | almost nobody (chip-level attacks) | Widevine **L1** on Android, Apple FairPlay on iPhone, PlayReady SL3000 |

**DRM** (digital rights management) means moving decryption *out of reach of your own code and of the user*, into a black box that the content owner trusts.

---

## 2. Why our AES-128 isn't DRM

Our flow:
```
browser JS ──GET /key──► server
           ◄── 16 bytes ── (the raw key, readable in DevTools → Network → key → Response)
hls.js: crypto.subtle.decrypt(key, chunk) → plain AAC → MediaSource → speakers
```
The key arrives **in the clear** (inside HTTPS, but readable by the page), and decryption happens **in JavaScript**. Anyone logged in can:
1. copy their cookie,
2. run `ffmpeg -headers "Cookie: …" -i 128.m3u8 -c copy song.m4a`,
3. and get the song, because ffmpeg follows the `#EXT-X-KEY` line exactly as hls.js does.

That's not a bug in our implementation; it's the limit of the whole category. The name for this category is **"clear key" encryption**. Its value is real but limited: no right-click saving, no shareable URLs, nothing playable on disk, and no access for people who aren't logged in.

---

## 3. The pieces of real DRM

```
┌────────────────────────── the browser ──────────────────────────┐
│                                                                   │
│  your JavaScript (player)                                         │
│      │  EME API: "here's encrypted data, please play it"          │
│      ▼                                                            │
│  ┌───────────── CDM (content decryption module) ──────────────┐  │
│  │  closed-source, obfuscated, signed by Google/Apple/Microsoft│  │
│  │  holds a device private key                                 │  │
│  │  decrypts the licence → gets content keys                   │  │
│  │  decrypts + DECODES the media → hands frames to the output  │  │
│  │  (on L1: all of this inside the hardware TEE)               │  │
│  └─────────────────────────────────────────────────────────────┘  │
└───────────────────────────────────────────────────────────────────┘
        ▲ licence request (encrypted to the licence server)
        │ licence response (keys encrypted to THIS device's CDM)
        ▼
  licence server (run by the service, or a paid multi-DRM vendor)
```

### EME: Encrypted Media Extensions
A W3C browser API. It lets JavaScript *ask* the browser to play encrypted media through a CDM, **without JavaScript ever seeing the key or the decrypted data**. JS only carries opaque messages between the CDM and the licence server.

### CDM: Content Decryption Module
The black box, built into the browser or OS, and supplied by a **key system** vendor:

| Key system | Owner | Where it runs |
|---|---|---|
| **Widevine** | Google | Chrome, Firefox, Edge, Android, Chromecast, many smart TVs |
| **PlayReady** | Microsoft | Edge, Windows, Xbox, many smart TVs |
| **FairPlay Streaming** | Apple | Safari, iPhone, iPad, Apple TV |
| ClearKey (`org.w3.clearkey`) | W3C standard | every EME browser; the key is visible to JS, so it's for testing only |

To reach every device, a real service must support **all three** (Widevine + PlayReady + FairPlay). That's called **multi-DRM**.

### Licence server
It decides *who may play what, for how long* (rental expiry, offline downloads, one stream at a time). It hands out content keys **encrypted so that only one specific CDM can unwrap them.**

### Security levels (Widevine's version)
| Level | Decryption | Decoding | Typical device |
|---|---|---|---|
| **L1** | in the hardware TEE (trusted execution environment) | in the TEE / secure video path | most Android phones, Chromecast, TVs |
| L2 | in the TEE | in normal software | rare |
| **L3** | in obfuscated software | in normal software | desktop Chrome/Firefox, rooted phones |

Services tie quality to level. Netflix sends at most **720p–1080p to L3** (desktop browsers) and **4K only to L1** devices with an **HDCP 2.2** encrypted cable to the screen. The high-value stream is only sent where it's hardest to steal.

---

## 4. Playing one song with Widevine, step by step

**Ahead of time (packaging):**
1. The audio is transcoded as we do, but packaged as **fragmented MP4 (CMAF)** instead of MPEG-TS.
2. It's encrypted with **Common Encryption (CENC)**, ISO 23001-7, usually the **`cbcs`** scheme: AES-CBC encrypting only parts of each sample. The same encrypted files then work for Widevine, PlayReady *and* FairPlay. You encrypt once and use several DRMs.
3. A **PSSH box** (protection system specific header) is put in the file. It says "this content needs key ID `abc…`; here is Widevine's data, here is PlayReady's".
4. The content key goes to the licence server's key store. It's never on the CDN.

Tools: Shaka Packager or Bento4 for packaging; key management through a multi-DRM vendor.

**At play time:**
```js
// 1. Does this browser have Widevine?
const access = await navigator.requestMediaKeySystemAccess("com.widevine.alpha", [{
  audioCapabilities: [{ contentType: 'audio/mp4; codecs="mp4a.40.2"' }],
}]);
const mediaKeys = await access.createMediaKeys();
await audio.setMediaKeys(mediaKeys);

// 2. The player sees the PSSH in the first chunk → "encrypted" event
audio.addEventListener("encrypted", async (e) => {
  const session = mediaKeys.createSession();

  // 3. The CDM produces a licence REQUEST: opaque bytes, signed with the
  //    device's private key. JavaScript can't read or forge it.
  session.addEventListener("message", async (msg) => {
    // 4. JS only carries it to the licence server (with the user's login)
    const licence = await fetch("/license/widevine", { method: "POST", body: msg.message });
    // 5. The response contains the content key ENCRYPTED for this CDM only
    await session.update(await licence.arrayBuffer());
  });
  await session.generateRequest(e.initDataType, e.initData);
});
// 6. From now on the CDM decrypts (and on L1 also decodes) every chunk
//    internally. The page gets sound; it never sees a key or a decrypted byte.
```

Compare with our flow: in step 5 we send **the raw key**. Widevine sends **the key wrapped for one device**, and only the CDM can unwrap it.

hls.js and Shaka Player handle all of this through configuration (`emeEnabled`, `drmSystems: { "com.widevine.alpha": { licenseUrl } }`), but it needs the **full** hls.js build. Our light build leaves out EME.

---

## 5. Even DRM gets broken

- **Widevine L3 was broken in 2019.** A security researcher (David Buchanan) extracted keys from Chrome's software CDM using a differential fault attack on its white-box AES. That's exactly why Netflix only trusts L3 with low resolutions.
- **Pirated "WEB-DL" rips** of shows appear online within hours of release. They come from leaked or extracted L1/L3 device keys, which Google then revokes.
- **The analog hole:** whatever happens inside the CDM, sound reaches your speakers. Recording the audio output (a loopback device, or a cable into another computer) captures a near-perfect copy. For **audio** this is trivially easy, so for music DRM mostly raises the effort; it doesn't stop a determined copier. Spotify's real protection is that its catalogue is cheap and convenient, plus legal contracts.
- **HDCP** (encryption on the HDMI cable) protects the last metre for video, and HDCP strippers exist too.

So DRM is **cost-raising, not absolute**. It turns "anyone can save the file" into "you need special skills, rooted hardware, or a capture device", and that's enough for studios to license their content.

---

## 6. Why we can't use it here

| Need | Reality for a personal project |
|---|---|
| A **Widevine licence**: an agreement with Google and its licence server certificate | Google grants these to companies with content deals, usually through partners; not to individuals |
| **FairPlay** credentials (the FPS deployment package) from Apple | Apple approves content distributors through the developer program; again, not for a hobby server |
| **PlayReady** licence from Microsoft | the same story |
| A licence server | self-host one (needs the above) or pay a multi-DRM vendor (Axinom, EZDRM, PallyCon, BuyDRM, AWS SPEKE partners) per licence issued |
| Packaging pipeline | fMP4/CMAF + CENC `cbcs` + PSSH, with Shaka Packager or Bento4. This part *is* free and could be done |

**EME ClearKey** is the free EME option, but its key is handed to JavaScript, so its security equals our AES-128 HLS. It would only change *how* the key is delivered, not *who* can read it.

---

## 7. What we could still add later (realistic)

| Idea | What it gives |
|---|---|
| **Per-user forensic watermarking**: slightly vary each user's copy in an inaudible way | you can't prevent a leak, but you can **trace it to the account**. Studios use this alongside DRM |
| **Key rotation**: a new key every N chunks (several `#EXT-X-KEY` lines) | an extracted key unlocks one stretch of a song, not the whole song; more work for a scripter |
| **Short-lived keys per session**: derive the chunk key per user, encrypting on the fly | a shared key only works for one user's session |
| **Concurrent-stream limits** | one account can't feed a whole group |
| **Anomaly detection**: one account pulling hundreds of keys an hour | catches scripted bulk downloading; our 60-keys-per-minute limit is a simple version of this |

---

## 8. Our setup vs real DRM

| | Our AES-128 HLS | Widevine L3 (desktop) | Widevine L1 / FairPlay (phone) |
|---|---|---|---|
| Right-click / network-tab save | blocked | blocked | blocked |
| Shared URLs | expire, need login | expire, need login + licence | same |
| Key visible to the page | **yes** | no | no |
| Decrypted audio visible to the page | **yes** (in MSE buffers) | no | no |
| A logged-in user with a script | **can download** | needs to break the CDM (hard) | needs chip-level attacks (very hard) |
| Recording the sound output | possible | possible | possible |
| Cost | free | licence agreement + licence server | same + hardware |

---

## Interview questions

**Q: Is HLS with AES-128 DRM?**
A: No. It's "clear key" encryption: the player gets the raw key over HTTPS and decrypts in JavaScript, so anyone who can play the content can extract the key. It stops casual saving and link sharing. DRM moves decryption into a closed CDM and delivers keys encrypted for that specific device.

**Q: How does browser DRM work?**
A: Through EME. The media is packaged as CENC-encrypted fMP4 with a PSSH box. When the player hits it, the browser's CDM creates a signed licence request. The page only forwards it to a licence server. The server returns content keys encrypted for that CDM. The CDM decrypts, and on L1 hardware also decodes, the media without exposing keys or decrypted frames to JavaScript.

**Q: Why do services need Widevine, PlayReady and FairPlay?**
A: Each platform ships only its own CDM: Widevine in Chrome and Android, PlayReady in Edge, Windows and Xbox, FairPlay on Apple devices. CENC with the `cbcs` scheme lets one encrypted package serve all three, each with its own licence server or a multi-DRM provider.

**Q: What's the difference between Widevine L1 and L3?**
A: L1 decrypts and decodes inside a hardware trusted execution environment. L3 is software-only and obfuscated. L3 has been broken, so services cap L3 devices at lower resolutions and reserve 4K for L1 with HDCP.

**Q: Can DRM stop piracy?**
A: It raises the cost; it can't stop it. Keys leak, CDMs get reverse-engineered, and the analog hole, recording the output, always remains, especially for audio. That's why studios pair DRM with forensic watermarking, to trace leaks to an account.

**Q: Why didn't you use DRM in your project?**
A: Widevine, PlayReady and FairPlay all require licence agreements and licence servers that are granted to content companies, not hobby projects. I implemented the strongest free standard layer instead: per-song AES-128 HLS, keys only for live sessions, signed expiring URLs, and no access to the originals. I documented exactly what it does and doesn't protect against.
