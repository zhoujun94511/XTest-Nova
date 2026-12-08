package com.openatx.xtest.nova.runner;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.SocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.List;
import java.util.Scanner;
import java.util.concurrent.atomic.AtomicInteger;

/** Exercises preflight and the actual hosted HTTP calls through a local test proxy. */
public final class PickerBridgeTest {
    public static void main(String[] args) throws Exception {
        String digest = new String(new char[64]).replace('\0', 'a');
        String picker = "com.google.android.providers.media.module/.PhotoPickerActivity";
        Config config = Config.parse(new String[]{"-p", "test.target", "--picker-fixture-sha256", digest, "--control-token", "active"});
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        AtomicInteger count = new AtomicInteger(), backs = new AtomicInteger();
        String[] phases = {"", "collections", "device", "album", "select"};
        String[] results = {"collections", "device", "album", "select", "confirm"};
        server.createContext("/", exchange -> {
            int i = count.getAndIncrement();
            String body;
            try (Scanner scanner = new Scanner(exchange.getRequestBody(), "UTF-8").useDelimiter("\\A")) {
                body = scanner.hasNext() ? scanner.next() : "";
            }
            boolean valid = i < phases.length && exchange.getRequestURI().getPath().equals("/v1/monkey/picker")
                    && body.contains("\"phase\":\"" + phases[i] + "\"") && body.contains("\"token\":\"active\"")
                    && body.contains("\"activity\":\"" + picker + "\"");
            byte[] bytes = (valid ? "{\"phase\":\"" + results[i] + "\"}" : "{}").getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(valid ? 200 : 409, bytes.length);
            try { exchange.getResponseBody().write(bytes); } finally { exchange.close(); }
        });
        ProxySelector original = ProxySelector.getDefault();
        ProxySelector.setDefault(new ProxySelector() {
            public List<Proxy> select(URI uri) { return Collections.singletonList(new Proxy(Proxy.Type.HTTP, server.getAddress())); }
            public void connectFailed(URI uri, SocketAddress address, IOException error) {}
        });
        server.start();
        try {
            ShellInput input = new ShellInput() {
                @Override void key(String code) { if ("KEYCODE_BACK".equals(code)) backs.incrementAndGet(); }
            };
            SpecialHandler handler = new SpecialHandler(config, input);
            for (String expected : results) {
                if (!"skip".equals(handler.preflight(picker)) || !expected.equals(handler.pickerPhase)) {
                    throw new AssertionError("missing picker phase " + expected);
                }
            }
            handler.preflight("test.target/.Camera");
            if (!handler.pickerPhase.isEmpty()) throw new AssertionError("phase survived returning to target");
            handler.preflight(picker); // The fake endpoint now returns a conflict.
            handler.preflight(picker); // Only re-observing the picker may send the fallback BACK.
            if (count.get() != 6 || backs.get() != 1) throw new AssertionError("unexpected picker retries or input");
        } finally {
            server.stop(0);
            ProxySelector.setDefault(original);
        }
    }
}
