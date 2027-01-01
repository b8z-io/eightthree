package dev.andybates.eightthree;

import android.net.LocalSocket;
import android.net.LocalSocketAddress;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;

/** Thin client for the root helper daemon over its filesystem Unix socket. */
final class HelperClient {
    static final String SOCKET_PATH = "/data/local/tmp/ntg6d.sock";

    private HelperClient() {}

    static JSONObject state() throws IOException {
        return request("STATE", 5000);
    }

    static JSONObject ping() throws IOException {
        return request("PING", 2500);
    }

    static JSONObject request(String command, int timeoutMs) throws IOException {
        try (LocalSocket socket = new LocalSocket()) {
            socket.connect(new LocalSocketAddress(SOCKET_PATH, LocalSocketAddress.Namespace.FILESYSTEM));
            socket.setSoTimeout(timeoutMs);
            OutputStream out = socket.getOutputStream();
            out.write((command + "\n").getBytes(StandardCharsets.UTF_8));
            out.flush();

            InputStream in = socket.getInputStream();
            ByteArrayOutputStream buf = new ByteArrayOutputStream(16384);
            int b;
            while ((b = in.read()) != -1) {
                if (b == '\n') break;
                buf.write(b);
            }
            if (buf.size() == 0) throw new IOException("helper closed the connection");
            String line = buf.toString(StandardCharsets.UTF_8.name());
            try {
                return new JSONObject(line);
            } catch (Exception e) {
                throw new IOException("bad response from helper: " + e.getMessage(), e);
            }
        }
    }
}
