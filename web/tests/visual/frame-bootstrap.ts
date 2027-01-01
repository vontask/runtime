/**
 * Browser-side bootstrap mirroring the script served by `internal/control/extensions`. It announces each document
 * before plugin code runs and answers the dashboard's challenge with a proof tied to that document.
 */
export const FRAME_BOOTSTRAP: string = `(function () {
    "use strict";

    if (Object.prototype.hasOwnProperty.call(window, "__runtimeExtensionBootstrap")) {
        return;
    }

    Object.defineProperty(window, "__runtimeExtensionBootstrap", {value: true, configurable: false});

    var parentWindow = window.parent;
    var post = parentWindow.postMessage.bind(parentWindow);
    var randomUUID = crypto.randomUUID.bind(crypto);
    var encoder = new TextEncoder();
    var startId = randomUUID();
    var pendingChallenge = null;
    var connectRequested = false;

    function answer() {
        if (pendingChallenge === null) {
            return;
        }

        var challenge = pendingChallenge;
        pendingChallenge = null;
        post({v: 1, id: randomUUID(), type: "ready", challenge: challenge, proof: proof(challenge)}, "*");
    }

    function proof(challenge) {
        var data = encoder.encode(startId + ":" + challenge);
        var first = 0xcbf29ce484222325n;
        var second = 0x84222325cbf29ce4n;
        var prime = 0x100000001b3n;

        for (var index = 0; index < data.length; index++) {
            var byte = BigInt(data[index]);
            first = BigInt.asUintN(64, (first ^ byte) * prime);
            second = BigInt.asUintN(64, (second ^ BigInt((data[index] + 0x9e) & 0xff)) * prime);
        }

        return first.toString(16).padStart(16, "0") + second.toString(16).padStart(16, "0");
    }

    window.addEventListener("message", function (event) {
        if (event.source !== parentWindow) {
            return;
        }

        var data = event.data;

        if (data === null || typeof data !== "object" || data.v !== 1 || data.type !== "challenge"
            || typeof data.challenge !== "string" || data.challenge.length === 0 || data.challenge.length > 200) {
            return;
        }

        pendingChallenge = data.challenge;

        if (connectRequested) {
            answer();
        }
    });

    window.addEventListener("runtime-extension-connect", function () {
        connectRequested = true;
        answer();
    });

    var names = ["RTCPeerConnection", "webkitRTCPeerConnection", "mozRTCPeerConnection", "RTCDataChannel"];

    for (var index = 0; index < names.length; index++) {
        try {
            Object.defineProperty(window, names[index], {value: undefined, configurable: false, writable: false});
        } catch {}
    }

    post({v: 1, id: randomUUID(), type: "start", startId: startId}, "*");
})();`;
