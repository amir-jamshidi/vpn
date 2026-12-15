import { connect } from "cloudflare:sockets";

// AtlasVPN Native VLESS-over-WebSocket Cloudflare Worker Backbone
const BRIDGE_UUID = "abe2c323-66e8-4f72-8994-989c3fa6b757";
const SECRET_PATH = "/atlas-bridge-9f3a7c2e";

function uuidToBytes(uuid) {
  const hex = uuid.replace(/-/g, "");
  const out = new Uint8Array(16);
  for (let i = 0; i < 16; i++) {
    out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

const EXPECTED_UUID = uuidToBytes(BRIDGE_UUID);

async function toArrayBuffer(data) {
  if (data instanceof ArrayBuffer) return data;
  if (data instanceof Blob) return await data.arrayBuffer();
  if (ArrayBuffer.isView(data)) {
    return data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength);
  }
  return new TextEncoder().encode(String(data)).buffer;
}

function parseVlessHeader(buf) {
  if (buf.byteLength < 24) return { error: "short_header:" + buf.byteLength };
  const view = new Uint8Array(buf);
  const version = view[0];
  for (let i = 0; i < 16; i++) {
    if (view[1 + i] !== EXPECTED_UUID[i]) return { error: "uuid_mismatch" };
  }
  const optLen = view[17];
  const cmd = view[18 + optLen];
  if (cmd !== 1) return { error: "cmd_not_tcp:" + cmd };
  const portIndex = 19 + optLen;
  const port = (view[portIndex] << 8) | view[portIndex + 1];
  const addrType = view[portIndex + 2];
  const addrIndex = portIndex + 3;
  let host = "";
  let dataIndex = 0;

  if (addrType === 1) {
    host = `${view[addrIndex]}.${view[addrIndex + 1]}.${view[addrIndex + 2]}.${view[addrIndex + 3]}`;
    dataIndex = addrIndex + 4;
  } else if (addrType === 2) {
    const len = view[addrIndex];
    host = new TextDecoder().decode(view.slice(addrIndex + 1, addrIndex + 1 + len));
    dataIndex = addrIndex + 1 + len;
  } else if (addrType === 3) {
    const dv = new DataView(buf, addrIndex, 16);
    const parts = [];
    for (let i = 0; i < 8; i++) parts.push(dv.getUint16(i * 2).toString(16));
    host = `[${parts.join(":")}]`;
    dataIndex = addrIndex + 16;
  } else {
    return { error: "bad_addr_type:" + addrType };
  }

  return { version, host, port, initialData: view.slice(dataIndex) };
}

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);

    if (url.pathname === SECRET_PATH + "/diag") {
      const h = url.searchParams.get("host") || "www.google.com";
      const p = Number(url.searchParams.get("port") || "443");
      try {
        const s = connect({ hostname: h, port: p });
        await s.opened;
        await s.close();
        return Response.json({ ok: true, target: `${h}:${p}` });
      } catch (e) {
        return Response.json({ ok: false, target: `${h}:${p}`, error: String(e) }, { status: 502 });
      }
    }

    if (url.pathname !== SECRET_PATH || (request.headers.get("Upgrade") || "").toLowerCase() !== "websocket") {
      return new Response("OK", { status: 200 });
    }

    const pair = new WebSocketPair();
    const client = pair[0];
    const server = pair[1];
    server.accept();

    let remoteSocket = null;
    let writer = null;
    let msgChain = Promise.resolve();

    const safeClose = (reason) => {
      try {
        if (reason) server.close(1011, String(reason).slice(0, 100));
        else server.close(1000, "done");
      } catch {}
      try { remoteSocket?.close(); } catch {}
    };

    server.addEventListener("message", (event) => {
      const data = event.data;
      msgChain = msgChain
        .then(async () => {
          const buf = await toArrayBuffer(data);

          if (!remoteSocket) {
            const parsed = parseVlessHeader(buf);
            if (parsed.error) {
              safeClose(parsed.error);
              return;
            }

            const respHeader = new Uint8Array([parsed.version, 0]);
            remoteSocket = connect({ hostname: parsed.host, port: parsed.port });
            writer = remoteSocket.writable.getWriter();

            if (parsed.initialData.byteLength > 0) {
              await writer.write(parsed.initialData);
            }

            let sentHeader = false;
            const pump = remoteSocket.readable
              .pipeTo(
                new WritableStream({
                  write(chunk) {
                    if (!sentHeader) {
                      sentHeader = true;
                      const combined = new Uint8Array(respHeader.byteLength + chunk.byteLength);
                      combined.set(respHeader, 0);
                      combined.set(chunk, respHeader.byteLength);
                      server.send(combined);
                    } else {
                      server.send(chunk);
                    }
                  },
                  close() { safeClose(); },
                  abort(e) { safeClose("ab:" + e); },
                })
              )
              .catch((e) => safeClose("rd:" + e));

            ctx.waitUntil(pump);
          } else {
            await writer.write(new Uint8Array(buf));
          }
        })
        .catch((e) => safeClose("ex:" + e));
    });

    server.addEventListener("close", () => {
      try { remoteSocket?.close(); } catch {}
    });

    return new Response(null, { status: 101, webSocket: client });
  },
};
