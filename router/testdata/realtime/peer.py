"""Browser peers for TestRealtimeWebRTCChrome; no microphone, camera or real provider."""

import sys
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright


NEGOTIATE = """async ({calls, live}) => {
  const caller = new RTCPeerConnection({iceServers: []});
  const provider = new RTCPeerConnection({iceServers: []});

  async function localSDP(pc, description) {
    await pc.setLocalDescription(description);
    if (pc.iceGatheringState !== 'complete') {
      await new Promise(resolve => {
        pc.onicegatheringstatechange = () => {
          if (pc.iceGatheringState === 'complete') resolve();
        };
      });
    }
    return pc.localDescription.sdp;
  }

  // The Go fixture passes the gateway's SDP offer to this peer.
  async function answerOffer() {
    const sdp = await (await fetch('/pending')).text();
    await provider.setRemoteDescription({type: 'offer', sdp});
    const reply = await localSDP(provider, await provider.createAnswer());
    return fetch('/reply', {method: 'POST', body: reply});
  }

  async function call() {
    const secret = await (await fetch('/token')).text();
    caller.addTransceiver('audio', {direction: 'recvonly'});
    const dc = caller.createDataChannel('oai-events');
    const accepted = new Promise((resolve, reject) => {
      dc.onopen = () => {
        if (live) {
          dc.send(JSON.stringify({type: 'session.close'}));
          return;
        }
        const canvas = document.createElement('canvas');
        canvas.width = canvas.height = 1;
        dc.send(JSON.stringify({
          type: 'conversation.item.create',
          item: {type: 'message', role: 'user', content: [
            {type: 'input_image', image_url: canvas.toDataURL()}
          ]}
        }));
      };
      dc.onmessage = event => resolve(event.data);
      provider.ondatachannel = ({channel}) => {
        channel.onmessage = async message => {
          try {
            const req = JSON.parse(message.data);
            if (live) {
              if (req.type !== 'session.close') throw new Error('bad Live event');
              channel.send(JSON.stringify({type: 'session.closed'}));
              return;
            }
            const pic = req.item.content[0];
            if (req.type !== 'conversation.item.create' || pic.type !== 'input_image') {
              throw new Error('bad image event');
            }
            const img = new Image();
            img.src = pic.image_url;
            await img.decode();
            channel.send(`received input_image ${img.naturalWidth}x${img.naturalHeight}`);
          } catch (error) {
            reject(error);
          }
        };
      };
    });
    const receive = answerOffer();
    const offer = await localSDP(caller, await caller.createOffer());
    const resp = await fetch(live ? live : calls, {
      method: 'POST',
      headers: {Authorization: 'Bearer ' + secret, 'Content-Type': live ? 'application/json' : 'application/sdp'},
      body: live ? JSON.stringify({session: {type: 'live', model: 'talk'}, transport: {type: 'webrtc', sdp: offer}}) : offer
    });
    if (resp.status !== 201) throw new Error('unexpected status: ' + resp.status);
    const result = live ? await resp.json() : null;
    await caller.setRemoteDescription({type: 'answer', sdp: live ? result.transport.sdp : await resp.text()});
    await receive;
    const receipt = await accepted;
    return {
      status: resp.status, location: resp.headers.get('Location'),
      state: caller.connectionState, channel: dc.readyState, receipt,
      sessionId: result?.session?.id
    };
  }

  try {
    const timeout = new Promise((_, reject) => setTimeout(() => reject(new Error(
      `peer timeout: ${caller.connectionState} / ${provider.connectionState}`
    )), 17000));
    return await Promise.race([call(), timeout]);
  } finally {
    caller.close();
    provider.close();
  }
}"""


def main(site, calls, mode='realtime'):
    live = calls if mode == 'live' else None
    if any(urlparse(address).hostname != '127.0.0.1' for address in (site, calls)):
        raise ValueError('only local test peers are allowed')
    with sync_playwright() as pw:
        browser = pw.chromium.launch(
            channel='chrome', headless=True,
            args=['--disable-background-networking', '--no-first-run'],
        )
        try:
            page = browser.new_page()
            page.route('**/*', lambda r: r.continue_() if r.request.url.startswith(
                (site + '/', calls)) else r.abort())
            page.goto(site, wait_until='domcontentloaded')
            result = page.evaluate(NEGOTIATE, {'calls': calls, 'live': live})
            print('Chrome', browser.version, result)
            expected = (dict(status=201, location=None, state='connected', channel='open',
                              receipt='{"type":"session.closed"}', sessionId='live_rtc_local')
                        if live else dict(status=201, location='/v1/realtime/calls/rtc_local',
                                          state='connected', channel='open', receipt='received input_image 1x1', sessionId=None))
            if result != expected:
                raise RuntimeError('unexpected WebRTC result')
        finally:
            browser.close()


if __name__ == '__main__':
    main(*sys.argv[1:])
