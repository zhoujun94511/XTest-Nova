package com.openatx.xtest.nova.runner;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.*;

class ShellInput {
    private static final ExecutorService COMMAND_OUTPUT_EXECUTOR = Executors.newCachedThreadPool(runnable -> {
        Thread thread = new Thread(runnable, "xtest-nova-command-output");
        thread.setDaemon(true);
        return thread;
    });
    boolean stopOnScreenOff;
    boolean screenOffObserved;
    Guard incidentGuard;
    interface TouchObservation { String read(String activity, String observed) throws Exception; }
    TouchObservation touchObservation;

    static final class TouchChanged extends IOException {
        TouchChanged() { super("touch ownership changed"); }
    }

    private String freshTouchHierarchy(String activity, String hierarchy) throws TouchChanged {
        try {
            return touchObservation == null ? hierarchy : touchObservation.read(activity, hierarchy);
        } catch (Exception unavailable) {
            throw new TouchChanged();
        }
    }

    String confirmTouch(String activity, String hierarchy, NodeExplorer.Node target, int x, int y, int endX, int endY) throws TouchChanged {
        if (touchObservation == null && !InteractiveWindows.guarded(hierarchy)) return hierarchy;
        String fresh = freshTouchHierarchy(activity, hierarchy);
        if (!InteractiveWindows.confirms(activity, hierarchy, fresh, target, x, y, endX, endY)) throw new TouchChanged();
        return fresh;
    }

    void confirmFieldFocus(String activity, String hierarchy, NodeExplorer.Node field) throws IOException {
        if (touchObservation == null && !InteractiveWindows.guarded(hierarchy)) return;
        String fresh;
        try {
            fresh = freshTouchHierarchy(activity, hierarchy);
        } catch (TouchChanged unavailable) {
            throw new IOException("field focus unavailable after tap", unavailable);
        }
        if (fresh != null && !InteractiveWindows.guarded(hierarchy) && !InteractiveWindows.guarded(fresh)) return;
        int x = field.centerX(), y = field.centerY();
        String owner = InteractiveWindows.touchOwner(hierarchy, field, x, y, x, y, false);
        if (fresh == null || owner == null || !owner.equals(InteractiveWindows.touchOwner(fresh, field, x, y, x, y, true)))
            throw new IOException("field focus changed after tap");
    }
    String launcherComponent = "";
    private long pointSequence;
    long inputSequence;
    private String lastPointId = "";

    String lastPointField() {
        return lastPointId.isEmpty() ? "" : ",\"pointId\":\"" + Guard.escape(lastPointId) + "\"";
    }

    static final class ScreenOff extends IOException {
        ScreenOff() { super("screen_off"); }
    }

    void requireInteractive() throws Exception {
        if (stopOnScreenOff && (screenOffObserved || screenIsOff())) {
            screenOffObserved = true;
            throw new ScreenOff();
        }
    }
    final TouchExclusions exclusions = new TouchExclusions();
    void requireAllowed(int x,int y,int endX,int endY) throws IOException {
        if (exclusions.blocks(x,y,endX,endY)) throw new IOException("input intersects a blocked control");
    }
		static void selfTest()throws Exception{
            for (String state : new String[] {"mInputShown=true", "mInputShown=false", "unavailable"}) {
                final int[] backs = {0};
                ShellInput keyboard = new ShellInput() {
                    @Override String output(long timeout, String... command) throws IOException {
                        if ("unavailable".equals(state)) throw new IOException("unavailable");
                        return state;
                    }
                    @Override void key(String code) { if ("KEYCODE_BACK".equals(code)) backs[0]++; }
                };
                keyboard.dismissVisibleKeyboard();
                if (backs[0] != ("mInputShown=true".equals(state) ? 1 : 0)) throw new AssertionError("unexpected IME back for " + state);
            }
            final int[] powerChecks = {0};
            ShellInput idle = new ShellInput() {
                @Override boolean screenIsOff() { powerChecks[0]++; return true; }
            };
            idle.requireInteractive();
            if (powerChecks[0] != 0) throw new AssertionError("disabled power guard queried the device");
            idle.stopOnScreenOff = true;
            try {
                idle.tap(10, 10);
                throw new AssertionError("tap was allowed after screen-off");
            } catch (ScreenOff stopped) {
                if (!idle.screenOffObserved || powerChecks[0] != 1) throw new AssertionError("screen-off was not recorded");
            }
            try {
                idle.run("am", "force-stop", "example.target");
                throw new AssertionError("recovery ran after screen-off");
            } catch (ScreenOff stopped) {
                if (powerChecks[0] != 1) throw new AssertionError("stopped session checked power again");
            }
            verifyPointTrace();
            String[] sleepCommand;
            if ("Android Runtime".equals(System.getProperty("java.runtime.name"))) {
                sleepCommand = new String[] {"/system/bin/sleep", "30"};
            } else {
                String javaName = System.getProperty("os.name", "").startsWith("Windows") ? "java.exe" : "java";
                File java = new File(new File(System.getProperty("java.home"), "bin"), javaName);
                sleepCommand = new String[] {java.getAbsolutePath(), "-cp", System.getProperty("java.class.path"),
                        Main.class.getName(), "--self-test-sleep"};
            }
			long started=System.nanoTime();
			try{
                new ShellInput().output(250, sleepCommand);
				throw new AssertionError("ShellInput timeout was not enforced");
			}catch(IOException expected){
				if(!String.valueOf(expected.getMessage()).contains("timed out"))throw expected;
			}
			if(TimeUnit.NANOSECONDS.toSeconds(System.nanoTime()-started)>=5)throw new AssertionError("ShellInput timeout blocked too long");
			System.out.println("ShellInput timeout self-test passed");
		}
    private static void verifyPointTrace() throws Exception {
        ByteArrayOutputStream captured = new ByteArrayOutputStream();
        ShellInput input = new ShellInput() {
            @Override String executeCommand(long timeout, String... command) throws IOException {
                if (!captured.toString("UTF-8").contains("\"state\":\"point_dispatched\""))
                    throw new AssertionError("command ran before its dispatch event");
                if ("swipe".equals(command[1])) throw new IOException("long press failed");
                return "";
            }
        };
        Config config = new Config();
        config.packageName = "example.target";
        config.requestId = "run";
        input.incidentGuard = new Guard(config, input);
        input.incidentGuard.activity = "example.target/.Probe";
        PrintStream original = System.out;
        try (PrintStream trace = new PrintStream(captured, true, "UTF-8")) {
            System.setOut(trace);
            input.tap(0, 42);
            try {
                input.longPress(7, 8);
                throw new AssertionError("failed input succeeded");
            } catch (IOException expected) {
                if (!"long press failed".equals(expected.getMessage())) throw expected;
            }
        } finally {
            System.setOut(original);
        }
        String[] events = captured.toString("UTF-8").trim().split("\\r?\\n");
        if (events.length != 4 || !events[0].contains("\"x\":0,\"y\":42") || !events[1].contains("\"outcome\":\"succeeded\"")
                || !events[2].contains("\"gesture\":\"long_press\"") || !events[3].contains("\"outcome\":\"failed\"")
                || !events[0].contains("run:point-1") || !events[1].contains("run:point-1")
                || !events[2].contains("run:point-2") || !events[3].contains("run:point-2"))
            throw new AssertionError("point command trace: " + Arrays.toString(events));
    }

    void tap(int x,int y)throws Exception{requireAllowed(x,y,x,y);run("input","tap",String.valueOf(x),String.valueOf(y));}
    void launchApp(String packageName) throws Exception {
        launchApp(packageName, false);
    }
    String launchApp(String packageName, boolean resetTargetTask) throws Exception {
        String resolution = output(5000, "cmd", "package", "resolve-activity", "--brief",
                "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-p", packageName);
        String component = "";
        for (String line : resolution.split("\n")) {
            String candidate = line.trim();
            if (candidate.startsWith(packageName + "/") && candidate.matches("[a-zA-Z0-9_.$]+/[a-zA-Z0-9_.$]+")) {
                component = candidate;
                break;
            }
        }
        if (component.isEmpty()) throw new IOException("No launcher Activity for " + packageName);
        launcherComponent = TouchExclusions.canonical(component);
        String result = output(15000, "am", "start", "-W", "-a", "android.intent.action.MAIN",
                "-c", "android.intent.category.LAUNCHER", "-n", component,
                "-f", resetTargetTask ? "0x10008000" : "0x10000000");
        if (result.startsWith("Error:") || result.contains("\nError:") || result.contains("Status: timeout"))
            throw new IOException("Launcher intent failed for " + packageName + ": " + result.trim());
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(2);
        String foreground;
        do {
            foreground = Guard.currentActivity(this);
            if (packageName.equals(SpecialHandler.activityPackage(foreground))) break;
            Thread.sleep(150);
        } while (System.nanoTime() < deadline);
        return foreground;
    }
    boolean screenIsOff() throws Exception {
        try {
            return Guard.screenOff(output(2000, "dumpsys", "power"));
        } catch (IOException unavailable) {
            return false;
        }
    }

    private static final Pattern INPUT_SHOWN = Pattern.compile("(?:^|\\s)mInputShown=(true|false)(?=\\s|$)");
    void dismissVisibleKeyboard() throws Exception {
        String state;
        try {
            state = output(2000, "dumpsys", "input_method");
        } catch (IOException unavailable) {
            return;
        }
        Matcher shown = INPUT_SHOWN.matcher(state);
        if (shown.find() && "true".equals(shown.group(1))) key("KEYCODE_BACK");
    }

    void wakeAndDismissKeyguard()throws Exception{
        if (stopOnScreenOff) return;
        // Keep this local to the active exploration session. Changing Android's global
        // stay-awake setting would leak test state into later runs.
        run("input","keyevent","KEYCODE_WAKEUP");
        run("wm","dismiss-keyguard");
        Thread.sleep(250L);
    }
    void longPress(int x,int y)throws Exception{requireAllowed(x,y,x,y);run("input","swipe",String.valueOf(x),String.valueOf(y),String.valueOf(x),String.valueOf(y),"800");}
    void key(String code)throws Exception{run("input","keyevent",code);}
    void keyCombination(String... codes)throws Exception{String[] command=new String[codes.length+2];command[0]="input";command[1]="keycombination";System.arraycopy(codes,0,command,2,codes.length);run(command);}
    void text(String token,String value)throws Exception{
        if(token==null||token.isEmpty())throw new IOException("Missing Runner control token");
        requireInteractive();
        inputSequence++;
        Guard.post("http://127.0.0.1:7912/v1/monkey/input-text","{\"token\":\""+Guard.escape(token)+"\",\"text\":\""+Guard.escape(value)+"\"}");
    }
    void swipe(int x1,int y1,int x2,int y2)throws Exception{lastPointId="";requireAllowed(x1,y1,x2,y2);run("input","swipe",String.valueOf(x1),String.valueOf(y1),String.valueOf(x2),String.valueOf(y2),"250");}
    private static final Pattern SIZE = Pattern.compile("(?m)^\\s*(Physical|Override) size:\\s*(\\d+)x(\\d+)\\s*$");
    private static final Pattern ROTATION = Pattern.compile("(?:SurfaceOrientation|orientation)\\s*[:=]\\s*([0-3])\\b");
    private static final Pattern DENSITY = Pattern.compile("(?:Override|Physical) density:\\s*(\\d+)");

    private static int displayNumber(String value) {
        if (value == null) return 0;
        try {
            return Math.max(0, Integer.parseInt(value));
        } catch (NumberFormatException unavailable) {
            return 0;
        }
    }

    SafeTouchRegion safeTouchRegion(String hierarchy) throws Exception {
        int start = hierarchy.indexOf("<hierarchy");
        int end = start < 0 ? -1 : hierarchy.indexOf('>', start);
        Map<String,String> header = end < 0 ? Collections.emptyMap() : NodeExplorer.Node.attributes(hierarchy.substring(start, end));
        int width = displayNumber(header.get("screen-width"));
        int height = displayNumber(header.get("screen-height"));
        if (width <= 0 || height <= 0) {
            try {
                Matcher sizes = SIZE.matcher(output(2000,"wm","size"));
                while (sizes.find()) {
                    width = displayNumber(sizes.group(2));
                    height = displayNumber(sizes.group(3));
                    if ("Override".equals(sizes.group(1))) break;
                }
                if (width <= 0 || height <= 0) return null;
                String rotation = header.get("rotation");
                if (rotation == null || !rotation.matches("[0-3]")) {
                    Matcher current = ROTATION.matcher(output(2000,"dumpsys","input"));
                    if (!current.find()) return null;
                    rotation = current.group(1);
                }
                if ("1".equals(rotation) || "3".equals(rotation)) {
                    int swap = width;
                    width = height;
                    height = swap;
                }
            } catch (IOException unavailable) {
                return null;
            }
        }
        int density = cachedDensity();
        return new SafeTouchRegion(width,height,density);
    }

    private int lastDensity = 160;
    private long lastDensityAt = 0L;

    private int cachedDensity() throws Exception {
        long now = System.nanoTime();
        if (lastDensityAt != 0L && (now - lastDensityAt) < 60_000_000_000L) {
            return lastDensity;
        }
        int density = lastDensity;
        try {
            Matcher densities = DENSITY.matcher(output(2000,"wm","density"));
            while (densities.find()) {
                int parsed = displayNumber(densities.group(1));
                if (parsed > 0) density = parsed;
            }
            lastDensity = density;
            lastDensityAt = now;
        } catch (IOException unavailable) { /* Minimum insets still apply. */ }
        return density;
    }
    void run(String... command)throws Exception{output(command);}
    String output(String... command)throws Exception{return output(10000,command);}
    String output(long timeoutMillis,String... command)throws Exception{
        if (command.length > 0 && ("input".equals(command[0]) || "am".equals(command[0])
                || (command.length > 1 && "wm".equals(command[0]) && "dismiss-keyguard".equals(command[1])))) {
            requireInteractive();
            inputSequence++;
        }
        boolean tap = command.length == 4 && "input".equals(command[0]) && "tap".equals(command[1]);
        boolean longPress = command.length == 7 && "input".equals(command[0]) && "swipe".equals(command[1])
                && command[2].equals(command[4]) && command[3].equals(command[5]) && "800".equals(command[6]);
        if (incidentGuard == null || !(tap || longPress)) return executeCommand(timeoutMillis, command);
        String activity = incidentGuard.activity == null ? "" : incidentGuard.activity;
        lastPointId = incidentGuard.config.requestId + ":point-" + (++pointSequence);
        String id = lastPointField();
        incidentGuard.emit("point_dispatched", activity, id + ",\"gesture\":\"" + (tap ? "tap" : "long_press")
                + "\",\"x\":" + Integer.parseInt(command[2]) + ",\"y\":" + Integer.parseInt(command[3]));
        try {
            String result = executeCommand(timeoutMillis, command);
            incidentGuard.emit("point_finished", activity, id + ",\"outcome\":\"succeeded\"");
            return result;
        } catch (Exception error) {
            incidentGuard.emit("point_finished", activity, id + ",\"outcome\":\"failed\"");
            throw error;
        }
    }

    String executeCommand(long timeoutMillis, String... command) throws Exception {
        final Process process=new ProcessBuilder(command).redirectErrorStream(true).start();
        try { process.getOutputStream().close(); } catch (IOException ignored) {}
        FutureTask<String> drain=new FutureTask<>(() -> {
            ByteArrayOutputStream out=new ByteArrayOutputStream();
            byte[] buffer=new byte[1024];
            try(InputStream input=process.getInputStream()){
                for(int count;(count=input.read(buffer))>=0;){
                    if(out.size()+count>4*1024*1024){process.destroyForcibly();throw new IOException("Command output too large");}
                    out.write(buffer,0,count);
                }
            }
            return out.toString("UTF-8");
        });
        COMMAND_OUTPUT_EXECUTOR.execute(drain);
        try {
            if(!process.waitFor(timeoutMillis,TimeUnit.MILLISECONDS)){
                process.destroyForcibly();
                try{process.getInputStream().close();}catch(IOException ignored){}
                drain.cancel(true);
                throw new IOException("Command timed out");
            }
            String output;
            try{output=drain.get(2,TimeUnit.SECONDS);}
            catch(ExecutionException error){
                Throwable cause=error.getCause();
                if(cause instanceof Exception)throw (Exception)cause;
                throw error;
            }
            catch(TimeoutException error){
                drain.cancel(true);
                throw new IOException("Command output did not close",error);
            }
            if(process.exitValue()!=0)throw new IOException("Command failed: "+Arrays.toString(command));
            return output;
        } finally {
            if (process.isAlive()) {
                process.destroyForcibly();
            }
            drain.cancel(true);
        }
    }
}
