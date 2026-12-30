// echoCancellation:true only guarantees an attempt to remove incoming WebRTC
// tracks. A local MediaStreamDestination alone does not have that guarantee.
export class VoiceOutput {
  private peers: RTCPeerConnection[] = [];
  private player?: HTMLAudioElement;
  private destination?: MediaStreamAudioDestinationNode;
  private closed = false;
  private receiver?: RTCRtpReceiver;
  private delay = 0;

  get latency() { return this.delay; }

  async connect(output: GainNode, mic: MediaStreamTrack, onEnded: () => void) {
    const modes = mic.getCapabilities?.().echoCancellation;
    if (Array.isArray(modes) && modes.includes("all")) {
      try {
        await mic.applyConstraints({ ...mic.getConstraints(), echoCancellation: { exact: "all" } });
        if (this.closed) return;
        if (mic.getSettings().echoCancellation === "all") {
          output.connect(output.context.destination);
          return;
        }
      } catch { /* An unavailable system reference still permits WebRTC AEC. */ }
    }
    if (this.closed) return;
    const destination = (output.context as AudioContext).createMediaStreamDestination();
    this.destination = destination;
    output.connect(destination);
    const player = this.player = new Audio();
    player.onerror = () => { if (!this.closed) onEnded(); };

    // Some WebViews disallow host ICE candidates. Preserve audible output and
    // microphone gating there, without assuming AEC covers the element itself.
    const useElement = () => {
      if (this.closed || player.srcObject === destination.stream) return;
      this.closePeers();
      this.delay = 0;
      player.srcObject = destination.stream;
    };
    try {
      const track = await this.loopback(destination.stream);
      if (this.closed) return;
      this.delay = 0.06;
      player.srcObject = new MediaStream([track]);
      track.onended = () => {
        if (this.closed) return;
        useElement();
        void player.play().catch(onEnded);
      };
    } catch {
      useElement();
    }
    if (!this.closed) await player.play();
  }

  // No signalling server, STUN/TURN or microphone track. Only the model
  // output crosses this in-page peer pair, then plays through one element.
  private async loopback(stream: MediaStream) {
    const sender = new RTCPeerConnection({ iceServers: [] });
    this.peers.push(sender);
    const receiver = new RTCPeerConnection({ iceServers: [] });
    this.peers.push(receiver);
    function relay(from: RTCPeerConnection, to: RTCPeerConnection) {
      const pending: RTCIceCandidate[] = [];
      from.onicecandidate = ({ candidate }) => {
        if (!candidate) return;
        if (to.remoteDescription) void to.addIceCandidate(candidate).catch(() => {});
        else pending.push(candidate);
      };
      return async () => {
        await to.setRemoteDescription(from.localDescription!);
        for (const candidate of pending) await to.addIceCandidate(candidate);
      };
    }
    const offer = relay(sender, receiver);
    const answer = relay(receiver, sender);
    sender.addTrack(stream.getAudioTracks()[0], stream);
    await sender.setLocalDescription(await sender.createOffer());
    await offer();
    await receiver.setLocalDescription(await receiver.createAnswer());
    await answer();
    const inbound = receiver.getReceivers()[0];
    // play() alone can succeed with an empty track and no connected peers.
    const deadline = performance.now() + 1200;
    while (!this.closed && performance.now() < deadline) {
      if (receiver.connectionState === "connected" && !inbound.track.muted) {
        this.receiver = inbound;
        return inbound.track;
      }
      await new Promise((resolve) => window.setTimeout(resolve, 25));
    }
    throw new Error("No WebRTC playout");
  }

  async measureDelay() {
    if (!this.receiver) return;
    try {
      const stats = await this.receiver.getStats();
      stats.forEach((s) => {
        if (s.type === "inbound-rtp" && s.jitterBufferEmittedCount > 0 && Number.isFinite(s.jitterBufferDelay)) {
          // One Opus packet plus measured average jitter-buffer residence.
          this.delay = Math.min(0.5, 0.02 + s.jitterBufferDelay / s.jitterBufferEmittedCount);
        }
      });
    } catch { /* Timing statistics are optional. */ }
  }

  private closePeers() {
    if (this.receiver) this.receiver.track.onended = null;
    this.receiver = undefined;
    for (const peer of this.peers) peer.close();
    this.peers = [];
  }

  close() {
    this.closed = true;
    if (this.player) {
      this.player.pause();
      this.player.srcObject = null;
    }
    this.closePeers();
    for (const track of this.destination?.stream.getTracks() ?? []) track.stop();
  }
}
