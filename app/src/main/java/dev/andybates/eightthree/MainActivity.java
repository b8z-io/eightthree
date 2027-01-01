package dev.andybates.eightthree;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.graphics.Color;
import android.graphics.Typeface;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.Process;
import android.text.SpannableString;
import android.text.Spanned;
import android.text.style.ForegroundColorSpan;
import android.text.style.StyleSpan;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public class MainActivity extends Activity {
    private static final String[] STEP_LABELS = {"USB", "CAR", "SHELL", "ROOT", "READY"};

    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService io = Executors.newSingleThreadExecutor();

    private boolean resumed = false;
    private boolean pollScheduled = false;
    private boolean helperOnline = false;
    private JSONObject lastState;
    private String lastLogSignature = "";

    // helper card
    private View helperDot;
    private TextView helperTitle;
    private TextView helperDetail;
    private LinearLayout helperCmdRow;
    private TextView helperCmd;

    // session card
    private TextView stageBadge;
    private TextView sessionTitle;
    private TextView sessionMessage;
    private final View[] stepBars = new View[STEP_LABELS.length];
    private final TextView[] stepLabels = new TextView[STEP_LABELS.length];
    private TextView startBtn;
    private TextView probeBtn;
    private TextView stopBtn;

    // head-unit card
    private TextView huBadge;
    private TextView huEmpty;
    private LinearLayout huContent;
    private TextView huRemote;
    private TextView huProfiles;
    private TextView huIni;
    private TextView huService;
    private TextView huBackup;
    private TextView huSites;

    // apply card
    private LinearLayout applyCard;
    private TextView applyHint;
    private TextView testBtn;
    private TextView persistBtn;
    private TextView revertBtn;

    // tuning card
    private LinearLayout tuneCard;
    private TextView tuneHint;
    private TextView touchBtn;
    private TextView aacBtn;
    private final TextView[] densityBtns = new TextView[3];

    // recon card
    private LinearLayout reconCard;
    private TextView reconHint;
    private TextView reconOutput;
    private TextView reconRunBtn;
    private TextView reconCopyBtn;
    private String lastReconText = "";

    // log card
    private ScrollView logScroll;
    private TextView logText;

    private String helperCommand() {
        int uid = Process.myUid();
        return "adb root && adb shell \"pkill -x ntg6d; sleep 1; rm -f /data/local/tmp/ntg6d.sock; setsid nohup /data/local/tmp/ntg6d --uid "
                + uid + " --log /data/local/tmp/ntg6d.log </dev/null >/dev/null 2>&1 &\"";
    }

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        buildUi();
        startBtn.setOnClickListener(v -> send("START", "Starting car session…"));
        probeBtn.setOnClickListener(v -> send("PROBE", "Re-inspecting head unit…"));
        stopBtn.setOnClickListener(v -> {
            sendSilently("STOP");
            toast("Stopping and restoring phone USB…");
        });
        testBtn.setOnClickListener(v -> confirm(
                "Enable fullscreen — test mode",
                "This patches a temporary copy of RemoteUI and writes the Android Auto geometry to the runtime config.\n\n"
                        + "It is non-persistent: the head unit goes back to stock after a reboot or when you press Revert. "
                        + "RemoteUI is restarted during the operation, so the MBUX display may flicker or go black for a few seconds.\n\n"
                        + "Keep the car powered and do not unplug the phone until it finishes.",
                "Apply test", () -> send("APPLY test", "Applying test patch…")));
        persistBtn.setOnClickListener(v -> confirm(
                "Make fullscreen permanent",
                "This writes the patched RemoteUI and Android Auto config to the head unit's internal storage. "
                        + "The app keeps a stock backup on the head unit and rolls back automatically if RemoteUI does not stay active.\n\n"
                        + "Only continue after the test mode showed a correct full-width image with accurate touch input.",
                "Write permanently", () -> send("APPLY persist", "Writing permanent patch…")));
        revertBtn.setOnClickListener(v -> confirm(
                "Revert to stock",
                "This removes any test mount, restores the stock RemoteUI from its on-head-unit backup, restores the Android Auto INI files and restarts RemoteUI.",
                "Revert", () -> send("REVERT", "Reverting head unit…")));
    }

    @Override
    protected void onResume() {
        super.onResume();
        resumed = true;
        schedulePoll(0);
    }

    @Override
    protected void onPause() {
        resumed = false;
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        io.shutdownNow();
        super.onDestroy();
    }

    // ------------------------------------------------------------------ UI construction

    private void buildUi() {
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(Ui.BG);

        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setClipToPadding(false);
        scroll.setOverScrollMode(View.OVER_SCROLL_NEVER);

        LinearLayout content = Ui.column(this);
        final int baseTop = Ui.dp(this, 14);
        final int baseBottom = Ui.dp(this, 30);
        content.setPadding(Ui.dp(this, 18), baseTop, Ui.dp(this, 18), baseBottom);
        scroll.addView(content, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        root.addView(scroll);

        root.setOnApplyWindowInsetsListener((v, insets) -> {
            content.setPadding(Ui.dp(this, 18), baseTop + insets.getSystemWindowInsetTop(),
                    Ui.dp(this, 18), baseBottom + insets.getSystemWindowInsetBottom());
            return insets;
        });

        setContentView(root);
        root.requestApplyInsets();

        // ---------- header ----------
        LinearLayout brandRow = Ui.row(this);
        TextView brand = Ui.caption(this, "NTG6 COMPANION");
        brand.setTextColor(Ui.TEAL);
        brandRow.addView(brand, Ui.lpWeight(1));
        brandRow.addView(Ui.badge(this, "ANDROID AUTO"));
        content.addView(brandRow, Ui.lpMatchWrap());

        TextView title = Ui.text(this, "Fullscreen,\nwithout the licence.", 31, Ui.TEXT, true);
        title.setLineSpacing(Ui.dp(this, 1), 0.96f);
        Ui.margins(title, 0, 14, 0, 0);
        content.addView(title, Ui.lpMatchWrap());

        TextView sub = Ui.text(this,
                "Turns your OnePlus 5T into the USB helper that unlocks full-width Android Auto on Mercedes MBUX NTG6. No MBLink licence. No Raspberry Pi.",
                14, Ui.MUTED, false);
        Ui.margins(sub, 0, 10, 0, 0);
        content.addView(sub, Ui.lpMatchWrap());

        // ---------- helper card ----------
        LinearLayout helperCard = Ui.card(this);
        Ui.margins(helperCard, 0, 20, 0, 0);
        content.addView(helperCard, Ui.lpMatchWrap());

        LinearLayout helperHead = Ui.row(this);
        helperDot = Ui.dot(this, Ui.DIM, 9);
        helperHead.addView(helperDot);
        helperTitle = Ui.text(this, "Phone helper", 15, Ui.TEXT, true);
        helperHead.addView(helperTitle, Ui.lpWeight(1));
        Ui.margins(helperTitle, 9, 0, 0, 0);
        TextView helperTag = Ui.caption(this, "ROOT DAEMON");
        helperHead.addView(helperTag);
        helperCard.addView(helperHead, Ui.lpMatchWrap());

        helperDetail = Ui.text(this, "Checking for the root helper…", 13, Ui.MUTED, false);
        Ui.margins(helperDetail, 0, 10, 0, 0);
        helperCard.addView(helperDetail, Ui.lpMatchWrap());

        helperCmdRow = Ui.column(this);
        Ui.margins(helperCmdRow, 0, 12, 0, 0);
        helperCard.addView(helperCmdRow, Ui.lpMatchWrap());

        LinearLayout cmdHead = Ui.row(this);
        cmdHead.addView(Ui.caption(this, "START IT OVER ADB"), Ui.lpWeight(1));
        TextView copyBtn = Ui.button(this, "Copy", Ui.ButtonKind.SECONDARY);
        copyBtn.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        copyBtn.setMinHeight(0);
        copyBtn.setPadding(Ui.dp(this, 12), Ui.dp(this, 5), Ui.dp(this, 12), Ui.dp(this, 5));
        copyBtn.setOnClickListener(v -> {
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            cm.setPrimaryClip(ClipData.newPlainText("NTG6 helper command", helperCommand()));
            toast("Command copied");
        });
        cmdHead.addView(copyBtn);
        helperCmdRow.addView(cmdHead, Ui.lpMatchWrap());

        LinearLayout cmdBox = Ui.column(this);
        cmdBox.setBackground(Ui.round(Ui.BLACK, 12, this, Ui.STROKE, 1));
        cmdBox.setPadding(Ui.dp(this, 12), Ui.dp(this, 11), Ui.dp(this, 12), Ui.dp(this, 11));
        Ui.margins(cmdBox, 0, 7, 0, 0);
        helperCmdRow.addView(cmdBox, Ui.lpMatchWrap());

        // Full-width text (no weight): a weighted, selectable TextView measures badly in a row.
        helperCmd = Ui.mono(this, helperCommand(), 11, Ui.TEAL);
        cmdBox.addView(helperCmd, Ui.lpMatchWrap());

        TextView helperHow = Ui.button(this, "One-time setup: run tools/install.sh from the project on your Mac", Ui.ButtonKind.GHOST);
        helperHow.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        helperHow.setMinHeight(Ui.dp(this, 40));
        helperHow.setPadding(Ui.dp(this, 4), Ui.dp(this, 8), Ui.dp(this, 4), Ui.dp(this, 4));
        Ui.margins(helperHow, 0, 8, 0, 0);
        helperHow.setOnClickListener(v -> showHelp());
        helperCmdRow.addView(helperHow, Ui.lpMatchWrap());

        // ---------- session card ----------
        LinearLayout sessionCard = Ui.card(this);
        Ui.margins(sessionCard, 0, 14, 0, 0);
        content.addView(sessionCard, Ui.lpMatchWrap());

        LinearLayout sessionHead = Ui.row(this);
        sessionHead.addView(Ui.caption(this, "CAR SESSION"), Ui.lpWeight(1));
        stageBadge = Ui.badge(this, "IDLE");
        sessionHead.addView(stageBadge);
        sessionCard.addView(sessionHead, Ui.lpMatchWrap());

        sessionTitle = Ui.text(this, "Ready when you are.", 23, Ui.TEXT, true);
        Ui.margins(sessionTitle, 0, 13, 0, 0);
        sessionCard.addView(sessionTitle, Ui.lpMatchWrap());

        sessionMessage = Ui.text(this, "Start a session while the phone is unplugged, then plug it into the car's media USB port.",
                14, Ui.MUTED, false);
        Ui.margins(sessionMessage, 0, 8, 0, 0);
        sessionCard.addView(sessionMessage, Ui.lpMatchWrap());

        LinearLayout steps = Ui.row(this);
        Ui.margins(steps, 0, 18, 0, 0);
        sessionCard.addView(steps, Ui.lpMatchWrap());
        for (int i = 0; i < STEP_LABELS.length; i++) {
            LinearLayout col = Ui.column(this);
            col.setGravity(Gravity.CENTER_HORIZONTAL);
            LinearLayout.LayoutParams cp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
            if (i > 0) cp.leftMargin = Ui.dp(this, 5);
            steps.addView(col, cp);

            View bar = new View(this);
            bar.setBackground(Ui.round(Ui.SURFACE_3, 4, this, 0, 0));
            LinearLayout.LayoutParams bp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, Ui.dp(this, 4));
            col.addView(bar, bp);
            stepBars[i] = bar;

            TextView lab = Ui.text(this, STEP_LABELS[i], 9.5f, Ui.DIM, true);
            lab.setLetterSpacing(0.08f);
            lab.setGravity(Gravity.CENTER);
            Ui.margins(lab, 0, 7, 0, 0);
            col.addView(lab, Ui.lpMatchWrap());
            stepLabels[i] = lab;
        }

        LinearLayout sessionButtons = Ui.row(this);
        Ui.margins(sessionButtons, 0, 16, 0, 0);
        sessionCard.addView(sessionButtons, Ui.lpMatchWrap());

        startBtn = Ui.button(this, "Start car session", Ui.ButtonKind.PRIMARY);
        sessionButtons.addView(startBtn, Ui.lpWeight(1));
        probeBtn = Ui.button(this, "Inspect again", Ui.ButtonKind.SECONDARY);
        Ui.margins(probeBtn, 8, 0, 0, 0);
        sessionButtons.addView(probeBtn, Ui.lpWeight(1));
        stopBtn = Ui.button(this, "Restore phone USB", Ui.ButtonKind.SECONDARY);
        Ui.margins(stopBtn, 8, 0, 0, 0);
        sessionButtons.addView(stopBtn, Ui.lpWeight(1));

        TextView safety = Ui.text(this,
                "Use the car's media USB port (phone/screen icon), not a charge-only socket. Keep the display awake and the car powered while applying. The phone switches to a private NCM gadget, so Android Auto is unavailable until you restore phone USB.",
                12, Ui.DIM, false);
        Ui.margins(safety, 0, 12, 0, 0);
        sessionCard.addView(safety, Ui.lpMatchWrap());

        // ---------- head-unit card ----------
        LinearLayout huCard = Ui.card(this);
        Ui.margins(huCard, 0, 14, 0, 0);
        content.addView(huCard, Ui.lpMatchWrap());

        LinearLayout huHead = Ui.row(this);
        huHead.addView(Ui.caption(this, "HEAD UNIT"), Ui.lpWeight(1));
        huBadge = Ui.badge(this, "NOT CONNECTED");
        huHead.addView(huBadge);
        huCard.addView(huHead, Ui.lpMatchWrap());

        huEmpty = Ui.text(this,
                "Connect to inspect the car. Inspection is read-only: it reads RemoteUI, its resolution switch and the Android Auto INI files without changing anything.",
                14, Ui.MUTED, false);
        Ui.margins(huEmpty, 0, 12, 0, 0);
        huCard.addView(huEmpty, Ui.lpMatchWrap());

        huContent = Ui.column(this);
        huContent.setVisibility(View.GONE);
        Ui.margins(huContent, 0, 4, 0, 0);
        huCard.addView(huContent, Ui.lpMatchWrap());

        huRemote = addInfoRow(huContent, "RemoteUI");
        huProfiles = addInfoRow(huContent, "Resolution");
        huIni = addInfoRow(huContent, "AA config");
        huService = addInfoRow(huContent, "Service");
        huBackup = addInfoRow(huContent, "Backups");

        huSites = Ui.mono(this, "", 11, Ui.MUTED);
        huSites.setBackground(Ui.round(Ui.BLACK, 12, this, Ui.STROKE, 1));
        huSites.setPadding(Ui.dp(this, 12), Ui.dp(this, 10), Ui.dp(this, 12), Ui.dp(this, 10));
        Ui.margins(huSites, 0, 12, 0, 0);
        huContent.addView(huSites, Ui.lpMatchWrap());

        // ---------- apply card ----------
        applyCard = Ui.card(this);
        applyCard.setBackground(Ui.gradient(Color.parseColor("#1B1508"), Color.parseColor("#0E1219"), 20, this, Color.parseColor("#473714")));
        Ui.margins(applyCard, 0, 14, 0, 0);
        applyCard.setVisibility(View.GONE);
        content.addView(applyCard, Ui.lpMatchWrap());

        applyCard.addView(Ui.caption(this, "FULLSCREEN ANDROID AUTO"), Ui.lpMatchWrap());
        TextView applyTitle = Ui.text(this, "Use the whole MBUX display.", 22, Ui.TEXT, true);
        Ui.margins(applyTitle, 0, 11, 0, 0);
        applyCard.addView(applyTitle, Ui.lpMatchWrap());

        applyHint = Ui.text(this,
                "Test first. The test is reversible and non-persistent; make it permanent only after Android Auto fills the 1920 × 720 display with round icons and accurate touches.",
                14, Color.parseColor("#C9B98F"), false);
        Ui.margins(applyHint, 0, 8, 0, 0);
        applyCard.addView(applyHint, Ui.lpMatchWrap());

        testBtn = Ui.button(this, "Enable fullscreen · test", Ui.ButtonKind.PRIMARY);
        Ui.margins(testBtn, 0, 16, 0, 0);
        applyCard.addView(testBtn, Ui.lpMatchWrap());

        persistBtn = Ui.button(this, "Make permanent", Ui.ButtonKind.SECONDARY);
        Ui.margins(persistBtn, 0, 8, 0, 0);
        applyCard.addView(persistBtn, Ui.lpMatchWrap());

        revertBtn = Ui.button(this, "Revert to stock", Ui.ButtonKind.DANGER);
        Ui.margins(revertBtn, 0, 8, 0, 0);
        applyCard.addView(revertBtn, Ui.lpMatchWrap());

        TextView applyNote = Ui.text(this,
                "The app patches the 720P switch inside RemoteUI (all three profiles → 1920×720), updates the Android Auto geometry, and adds the hidden [ScreenInfo1080] profile (1920×1080 with 360 px vertical margins) so AA renders a true 1920×720 active area instead of stretching.",
                12, Ui.DIM, false);
        Ui.margins(applyNote, 0, 12, 0, 0);
        applyCard.addView(applyNote, Ui.lpMatchWrap());

        // ---------- tuning card ----------
        tuneCard = Ui.card(this);
        Ui.margins(tuneCard, 0, 14, 0, 0);
        tuneCard.setVisibility(View.GONE);
        content.addView(tuneCard, Ui.lpMatchWrap());

        tuneCard.addView(Ui.caption(this, "TUNING · EXPERIMENTAL"), Ui.lpMatchWrap());
        TextView tuneTitle = Ui.text(this, "Dial in Android Auto.", 20, Ui.TEXT, true);
        Ui.margins(tuneTitle, 0, 10, 0, 0);
        tuneCard.addView(tuneTitle, Ui.lpMatchWrap());

        tuneHint = Ui.text(this,
                "Changes are written to the Android Auto config, RemoteUI restarts, and the previous values are restored automatically if RemoteUI does not stay active.",
                13, Ui.MUTED, false);
        Ui.margins(tuneHint, 0, 8, 0, 0);
        tuneCard.addView(tuneHint, Ui.lpMatchWrap());

        touchBtn = Ui.button(this, "Touch geometry: stock 1280×720", Ui.ButtonKind.SECONDARY);
        tuneCard.addView(touchBtn, Ui.lpMatchWrap());
        Ui.margins(touchBtn, 0, 14, 0, 0);
        touchBtn.setOnClickListener(v -> {
            JSONObject st = lastState;
            JSONObject tune = st == null ? null : st.optJSONObject("tune");
            boolean display = tune != null && "display".equals(tune.optString("touch_mode", "stock"));
            send("TUNE touch=" + (display ? "stock" : "display"), display ? "Touch geometry → stock 1280×720" : "Touch geometry → 1920×720");
        });

        aacBtn = Ui.button(this, "AAC audio: Off", Ui.ButtonKind.SECONDARY);
        tuneCard.addView(aacBtn, Ui.lpMatchWrap());
        Ui.margins(aacBtn, 0, 8, 0, 0);
        aacBtn.setOnClickListener(v -> {
            JSONObject st = lastState;
            JSONObject tune = st == null ? null : st.optJSONObject("tune");
            boolean on = tune != null && tune.optBoolean("aac", false);
            send("TUNE aac=" + (on ? "off" : "on"), on ? "AAC audio off" : "AAC audio on");
        });

        LinearLayout densityRow = Ui.row(this);
        tuneCard.addView(densityRow, Ui.lpMatchWrap());
        Ui.margins(densityRow, 0, 8, 0, 0);
        String[] dKeys = {"compact", "normal", "large"};
        String[] dLabels = {"Compact", "Normal", "Large"};
        for (int i = 0; i < dKeys.length; i++) {
            final String key = dKeys[i];
            TextView b = Ui.button(this, dLabels[i], Ui.ButtonKind.SECONDARY);
            b.setOnClickListener(v -> send("TUNE density=" + key, "UI density → " + key));
            LinearLayout.LayoutParams bp = Ui.lpWeight(1);
            if (i > 0) bp.leftMargin = Ui.dp(this, 8);
            densityRow.addView(b, bp);
            densityBtns[i] = b;
        }

        TextView tuneNote = Ui.text(this,
                "Touch 1920×720: test taps and map pinch on the car screen. AAC: test media audio. Density: Compact 200/180, Normal 240/200, Large 280/220 (density/actualDensity).",
                11, Ui.DIM, false);
        tuneCard.addView(tuneNote, Ui.lpMatchWrap());
        Ui.margins(tuneNote, 0, 12, 0, 0);

        // ---------- recon card ----------
        reconCard = Ui.card(this);
        Ui.margins(reconCard, 0, 14, 0, 0);
        reconCard.setVisibility(View.GONE);
        content.addView(reconCard, Ui.lpMatchWrap());

        reconCard.addView(Ui.caption(this, "CAR RECON · READ ONLY"), Ui.lpMatchWrap());
        TextView reconTitle = Ui.text(this, "Look under the hood.", 20, Ui.TEXT, true);
        Ui.margins(reconTitle, 0, 10, 0, 0);
        reconCard.addView(reconTitle, Ui.lpMatchWrap());

        reconHint = Ui.text(this,
                "Read-only snapshot of the head unit's Linux side: identity, network and vehicle-bus hints, processes, systemd services, mounts and config directory listings. Nothing is written, restarted or changed.",
                13, Ui.MUTED, false);
        Ui.margins(reconHint, 0, 8, 0, 0);
        reconCard.addView(reconHint, Ui.lpMatchWrap());

        LinearLayout reconButtons = Ui.row(this);
        reconCard.addView(reconButtons, Ui.lpMatchWrap());
        Ui.margins(reconButtons, 0, 14, 0, 0);
        reconRunBtn = Ui.button(this, "Run reconnaissance", Ui.ButtonKind.PRIMARY);
        reconButtons.addView(reconRunBtn, Ui.lpWeight(1));
        reconCopyBtn = Ui.button(this, "Copy", Ui.ButtonKind.SECONDARY);
        LinearLayout.LayoutParams rcp = Ui.lpWeight(1);
        rcp.leftMargin = Ui.dp(this, 8);
        reconButtons.addView(reconCopyBtn, rcp);
        reconRunBtn.setOnClickListener(v -> send("RECON", "Running read-only reconnaissance…"));
        reconCopyBtn.setOnClickListener(v -> {
            if (lastReconText.isEmpty()) return;
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            cm.setPrimaryClip(ClipData.newPlainText("EightThree recon", lastReconText));
            toast("Recon copied");
        });

        ScrollView reconScroll = new ScrollView(this);
        reconScroll.setBackground(Ui.round(Ui.BLACK, 12, this, Ui.STROKE, 1));
        reconScroll.setPadding(Ui.dp(this, 12), Ui.dp(this, 10), Ui.dp(this, 12), Ui.dp(this, 10));
        reconScroll.setVerticalScrollBarEnabled(true);
        Ui.margins(reconScroll, 0, 12, 0, 0);
        LinearLayout.LayoutParams rsp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, Ui.dp(this, 220));
        reconCard.addView(reconScroll, rsp);
        reconOutput = Ui.mono(this, "", 10, Color.parseColor("#B8C4D4"));
        reconOutput.setTextIsSelectable(true);
        reconScroll.addView(reconOutput, new ScrollView.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        // ---------- log card ----------
        LinearLayout logCard = Ui.card(this);
        Ui.margins(logCard, 0, 14, 0, 0);
        content.addView(logCard, Ui.lpMatchWrap());

        LinearLayout logHead = Ui.row(this);
        logHead.addView(Ui.caption(this, "HELPER LOG"), Ui.lpWeight(1));
        TextView clearLog = Ui.button(this, "Clear", Ui.ButtonKind.GHOST);
        clearLog.setTextSize(TypedValue.COMPLEX_UNIT_SP, 11);
        clearLog.setMinHeight(0);
        clearLog.setPadding(Ui.dp(this, 8), Ui.dp(this, 3), Ui.dp(this, 8), Ui.dp(this, 3));
        clearLog.setOnClickListener(v -> sendSilently("CLEAR_LOGS"));
        logHead.addView(clearLog);
        logCard.addView(logHead, Ui.lpMatchWrap());

        logScroll = new ScrollView(this);
        logScroll.setBackground(Ui.round(Ui.BLACK, 12, this, Ui.STROKE, 1));
        logScroll.setPadding(Ui.dp(this, 12), Ui.dp(this, 10), Ui.dp(this, 12), Ui.dp(this, 10));
        logScroll.setVerticalScrollBarEnabled(true);
        Ui.margins(logScroll, 0, 10, 0, 0);
        LinearLayout.LayoutParams lsp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, Ui.dp(this, 230));
        logCard.addView(logScroll, lsp);

        logText = Ui.mono(this, "Waiting for the helper…", 11, Color.parseColor("#B8C4D4"));
        logText.setTextIsSelectable(false);
        logScroll.addView(logText, new ScrollView.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        TextView footer = Ui.text(this, "Open source · GPL-3.0 · No telemetry · Changes are logged on the head unit", 11, Ui.DIM, false);
        footer.setGravity(Gravity.CENTER);
        Ui.margins(footer, 0, 18, 0, 0);
        content.addView(footer, Ui.lpMatchWrap());

        // initial state
        renderHelperOffline("Checking for the root helper…");
    }

    private TextView addInfoRow(LinearLayout parent, String label) {
        LinearLayout row = Ui.row(this);
        row.setGravity(Gravity.TOP);
        Ui.margins(row, 0, 11, 0, 0);
        parent.addView(row, Ui.lpMatchWrap());
        TextView lab = Ui.caption(this, label);
        lab.setTextSize(TypedValue.COMPLEX_UNIT_SP, 10);
        row.addView(lab, new LinearLayout.LayoutParams(Ui.dp(this, 88), ViewGroup.LayoutParams.WRAP_CONTENT));
        TextView val = Ui.text(this, "—", 13, Ui.TEXT, false);
        val.setLineSpacing(Ui.dp(this, 2), 1f);
        row.addView(val, Ui.lpWeight(1));
        return val;
    }

    // ------------------------------------------------------------------ polling + commands

    private void schedulePoll(long delayMs) {
        if (!resumed || pollScheduled) return;
        pollScheduled = true;
        main.postDelayed(() -> {
            pollScheduled = false;
            if (!resumed) return;
            io.execute(() -> {
                JSONObject st = null;
                try {
                    st = HelperClient.state();
                } catch (Exception ignored) {
                }
                final JSONObject result = st;
                main.post(() -> {
                    if (!resumed) return;
                    handleState(result);
                    schedulePoll(650);
                });
            });
        }, delayMs);
    }

    private void send(String command, String toastText) {
        toast(toastText);
        io.execute(() -> {
            String err = null;
            try {
                JSONObject r = HelperClient.request(command, 4000);
                if (!r.optBoolean("ok", false)) err = r.optString("error", "Command refused");
            } catch (Exception e) {
                err = e.getMessage() == null ? "Helper not reachable" : e.getMessage();
            }
            final String ferr = err;
            main.post(() -> {
                if (ferr != null) toast(ferr);
                schedulePoll(150);
            });
        });
    }

    private void sendSilently(String command) {
        io.execute(() -> {
            try {
                HelperClient.request(command, 4000);
            } catch (Exception ignored) {
            }
            main.post(() -> schedulePoll(150));
        });
    }

    private void toast(String s) {
        Toast.makeText(this, s, Toast.LENGTH_SHORT).show();
    }

    // ------------------------------------------------------------------ state rendering

    private void handleState(JSONObject st) {
        if (st == null) {
            helperOnline = false;
            renderHelperOffline("Root helper is not running. Start it once with tools/install.sh, or use the ADB command below after a phone reboot.");
            renderSessionOffline();
            renderHuOffline();
            applyCard.setVisibility(View.GONE);
            tuneCard.setVisibility(View.GONE);
            reconCard.setVisibility(View.GONE);
            logText.setText("Helper offline.\n\n" + helperCommand());
            return;
        }
        helperOnline = true;
        lastState = st;
        renderHelperOnline(st);
        renderSession(st);
        renderHu(st);
        renderApply(st);
        renderTune(st);
        renderRecon(st);
        renderLogs(st);
    }

    private void renderHelperOffline(String detail) {
        Ui.setDot(helperDot, Ui.DIM);
        helperTitle.setText("Helper not running");
        helperDetail.setText(detail);
        helperCmdRow.setVisibility(View.VISIBLE);
        helperCmd.setText(helperCommand());
    }

    private void renderHelperOnline(JSONObject st) {
        Ui.setDot(helperDot, Ui.GREEN);
        helperTitle.setText("Helper running");
        helperCmdRow.setVisibility(View.GONE);
        String root = st.optBoolean("helper_root", false) ? "with root access" : "WITHOUT root — restart it with tools/start-helper.sh over adb";
        helperDetail.setText("Connected over the local socket " + root + ". The helper stays on the phone until it is stopped or the phone reboots.");
    }

    private void renderSessionOffline() {
        Ui.setBadge(stageBadge, "OFFLINE", Ui.MUTED, Ui.SURFACE_2, Ui.STROKE);
        sessionTitle.setText("Helper offline.");
        sessionMessage.setText("Start the root helper on the phone, then press Start car session.");
        for (int i = 0; i < STEP_LABELS.length; i++) {
            stepBars[i].setBackground(Ui.round(Ui.SURFACE_3, 4, this, 0, 0));
            stepLabels[i].setTextColor(Ui.DIM);
        }
        startBtn.setVisibility(View.VISIBLE);
        probeBtn.setVisibility(View.GONE);
        stopBtn.setVisibility(View.GONE);
        Ui.enableButton(startBtn, false);
        startBtn.setText("Start car session");
    }

    private void renderSession(JSONObject st) {
        boolean busy = st.optBoolean("busy", false);
        boolean root = st.optBoolean("root", false);
        boolean session = st.optBoolean("session", false);
        String stage = st.optString("stage", "idle");
        String message = st.optString("message", "");
        String error = st.optString("error", "");

        String title;
        String badge;
        int badgeFg = Ui.MUTED, badgeBg = Ui.SURFACE_2, badgeStroke = Ui.STROKE;
        int activeStep = -1;
        int readyStep = -1;
        switch (stage) {
            case "preparing":
                title = "Preparing the phone…"; badge = "USB"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 0; break;
            case "waiting_car":
                title = "Waiting for the car…"; badge = "WAITING"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 1; break;
            case "linking":
                title = "Car found. Linking…"; badge = "LINKING"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 2; break;
            case "acquiring":
                title = "Opening the channel…"; badge = "SHELL"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 2; break;
            case "escalating":
                title = "Escalating on MBUX…"; badge = "ROOT"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 3; break;
            case "ready":
                title = "Connected to MBUX."; badge = "ROOT READY"; badgeFg = Ui.GREEN; badgeBg = Ui.GREEN_DARK; badgeStroke = Color.parseColor("#1E5A48"); readyStep = 4; break;
            case "applying":
                title = "Applying fullscreen…"; badge = "WRITING"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 4; break;
            case "tuning":
                title = "Applying tuning…"; badge = "TUNING"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 4; break;
            case "recon":
                title = "Running reconnaissance…"; badge = "RECON"; badgeFg = Ui.TEAL; badgeBg = Ui.SURFACE_2; badgeStroke = Ui.STROKE; activeStep = 4; break;
            case "applied":
                title = "Fullscreen is on."; badge = st.optString("applied", "test").equals("persist") ? "PERMANENT" : "TEST ACTIVE";
                badgeFg = st.optString("applied", "test").equals("persist") ? Ui.GREEN : Ui.AMBER;
                badgeBg = st.optString("applied", "test").equals("persist") ? Ui.GREEN_DARK : Ui.AMBER_DARK;
                badgeStroke = st.optString("applied", "test").equals("persist") ? Color.parseColor("#1E5A48") : Color.parseColor("#5A3D10");
                readyStep = 4; break;
            case "applying_placeholder":
                title = "Applying…"; badge = "WRITING"; activeStep = 4; break;
            case "reverting":
                title = "Reverting to stock…"; badge = "REVERTING"; badgeFg = Ui.AMBER; badgeBg = Ui.AMBER_DARK; badgeStroke = Color.parseColor("#5A3D10"); activeStep = 4; break;
            case "restoring":
                title = "Restoring phone USB…"; badge = "RESTORING"; activeStep = 0; break;
            case "error":
                title = "Stopped with an error."; badge = "ERROR"; badgeFg = Ui.RED; badgeBg = Ui.RED_DARK; badgeStroke = Color.parseColor("#5A262B"); break;
            case "idle":
            default:
                title = "Ready when you are."; badge = "IDLE"; break;
        }
        if (error != null && !error.isEmpty() && !error.equals(message) && !"error".equals(stage)) {
            message = message + "\n\nLast error: " + error;
        }
        Ui.setBadge(stageBadge, badge, badgeFg, badgeBg, badgeStroke);
        sessionTitle.setText(title);
        sessionMessage.setText(message == null || message.isEmpty() ? "Start a session while the phone is unplugged, then plug it into the car's media USB port." : message);

        for (int i = 0; i < STEP_LABELS.length; i++) {
            int color;
            if (readyStep >= 0) {
                color = i < readyStep ? Ui.TEAL : (i == readyStep ? Ui.GREEN : Ui.SURFACE_3);
            } else if (activeStep >= 0) {
                color = i < activeStep ? Ui.TEAL : (i == activeStep ? Ui.AMBER : Ui.SURFACE_3);
            } else {
                color = Ui.SURFACE_3;
            }
            stepBars[i].setBackground(Ui.round(color, 4, this, 0, 0));
            stepLabels[i].setTextColor(i == activeStep ? Ui.AMBER : (i < activeStep || readyStep >= 0 && i <= readyStep ? Ui.TEXT : Ui.DIM));
        }

        boolean writing = "applying".equals(stage) || "reverting".equals(stage) || "tuning".equals(stage);
        if (busy) {
            startBtn.setVisibility(View.GONE);
            probeBtn.setVisibility(View.GONE);
            stopBtn.setVisibility(View.VISIBLE);
            stopBtn.setText(writing ? "Writing — keep the phone connected" : "Stop & restore phone USB");
            Ui.enableButton(stopBtn, !writing);
        } else if (root && session) {
            startBtn.setVisibility(View.GONE);
            probeBtn.setVisibility(View.VISIBLE);
            Ui.enableButton(probeBtn, true);
            stopBtn.setVisibility(View.VISIBLE);
            stopBtn.setText("Restore phone USB");
            Ui.enableButton(stopBtn, true);
        } else if ("error".equals(stage) || session) {
            startBtn.setVisibility(View.VISIBLE);
            startBtn.setText("Try again");
            Ui.enableButton(startBtn, true);
            probeBtn.setVisibility(View.GONE);
            stopBtn.setVisibility(View.VISIBLE);
            stopBtn.setText("Restore phone USB");
            Ui.enableButton(stopBtn, true);
        } else {
            startBtn.setVisibility(View.VISIBLE);
            startBtn.setText("Start car session");
            Ui.enableButton(startBtn, true);
            probeBtn.setVisibility(View.GONE);
            stopBtn.setVisibility(View.GONE);
        }
    }

    private void renderHuOffline() {
        Ui.setBadge(huBadge, "NOT CONNECTED", Ui.MUTED, Ui.SURFACE_2, Ui.STROKE);
        huEmpty.setVisibility(View.VISIBLE);
        huContent.setVisibility(View.GONE);
    }

    private void renderHu(JSONObject st) {
        JSONObject hu = st.optJSONObject("hu");
        boolean root = st.optBoolean("root", false);
        String applied = st.optString("applied", "none");
        if (hu == null || !hu.optBoolean("connected", false) || !root) {
            String badge = "none".equals(applied) ? "NOT CONNECTED" : applied.toUpperCase(Locale.US);
            Ui.setBadge(huBadge, badge, "none".equals(applied) || "unknown".equals(applied) ? Ui.MUTED : Ui.AMBER,
                    "none".equals(applied) || "unknown".equals(applied) ? Ui.SURFACE_2 : Ui.AMBER_DARK,
                    "none".equals(applied) || "unknown".equals(applied) ? Ui.STROKE : Color.parseColor("#5A3D10"));
            huEmpty.setVisibility(View.VISIBLE);
            huContent.setVisibility(View.GONE);
            if (!"none".equals(applied)) {
                huEmpty.setText("A patch is recorded on the car from an earlier session. Start a new car session to inspect, keep or revert it.");
            } else {
                huEmpty.setText("Connect to inspect the car. Inspection is read-only: it reads RemoteUI, its resolution switch and the Android Auto INI files without changing anything.");
            }
            return;
        }

        String binary = hu.optString("binary_state", "unknown");
        boolean bind = hu.optBoolean("bind", false);
        String huBadgeText;
        int fg, bg, stroke;
        switch (binary) {
            case "patched":
                huBadgeText = bind ? "TEST + BIND" : "PERMANENT";
                fg = bind ? Ui.AMBER : Ui.GREEN; bg = bind ? Ui.AMBER_DARK : Ui.GREEN_DARK; stroke = bind ? Color.parseColor("#5A3D10") : Color.parseColor("#1E5A48");
                break;
            case "stock":
                huBadgeText = "STOCK";
                fg = Ui.MUTED; bg = Ui.SURFACE_2; stroke = Ui.STROKE; break;
            default:
                huBadgeText = "UNRECOGNISED";
                fg = Ui.RED; bg = Ui.RED_DARK; stroke = Color.parseColor("#5A262B"); break;
        }
        if ("test".equals(applied)) {
            huBadgeText = "TEST ACTIVE"; fg = Ui.AMBER; bg = Ui.AMBER_DARK; stroke = Color.parseColor("#5A3D10");
        } else if ("persist".equals(applied)) {
            huBadgeText = "PERMANENT"; fg = Ui.GREEN; bg = Ui.GREEN_DARK; stroke = Color.parseColor("#1E5A48");
        } else if ("none".equals(applied) && "stock".equals(binary)) {
            huBadgeText = "STOCK"; fg = Ui.MUTED; bg = Ui.SURFACE_2; stroke = Ui.STROKE;
        } else if ("unknown".equals(applied) || "unsupported".equals(binary)) {
            huBadgeText = "UNRECOGNISED"; fg = Ui.RED; bg = Ui.RED_DARK; stroke = Color.parseColor("#5A262B");
        }
        Ui.setBadge(huBadge, huBadgeText, fg, bg, stroke);
        huEmpty.setVisibility(View.GONE);
        huContent.setVisibility(View.VISIBLE);

        String md5 = hu.optString("remoteui_md5", "");
        long size = hu.optLong("remoteui_size", 0);
        if (md5.isEmpty()) {
            huRemote.setText("not readable");
        } else {
            String shortMd5 = md5.length() > 12 ? md5.substring(0, 12) + "…" : md5;
            String sizeStr = size > 0 ? String.format(Locale.US, "%.1f MB", size / 1048576.0) : "size unknown";
            String orig = hu.optBoolean("orig_backup", false) ? " · stock backup saved" : "";
            huRemote.setText(shortMd5 + " · " + sizeStr + orig);
        }

        int pairs = hu.optInt("pairs", 0);
        if (pairs > 0) {
            huProfiles.setText(pairs + " profile pair" + (pairs == 1 ? "" : "s") + " found in 720P switch · " + binary);
        } else {
            huProfiles.setText("720P resolution switch not found — refusing to patch");
        }

        StringBuilder ini = new StringBuilder();
        appendIf(ini, "displayWidth", hu.optString("aap_display_width", ""));
        appendIf(ini, "screenWidth", hu.optString("aap_screen_width", ""));
        appendIf(ini, "density", hu.optString("aap_density", ""));
        appendIf(ini, "aspect", hu.optString("aap_pixel_aspect", ""));
        if (ini.length() == 0) ini.append("no Android Auto geometry fields found");
        String tpl = hu.optString("template_state", "unknown");
        ini.append(" · template ").append(tpl);
        huIni.setText(ini.toString());

        String svc = hu.optString("service", "unknown");
        String bindText = bind ? " · bind mount active" : "";
        huService.setText("remoteui.service " + svc + bindText);

        boolean backup = hu.optBoolean("backup", false);
        huBackup.setText(backup ? "On head unit · /var/opt/swmp/mbtk/fs" : "none yet (created before first write)");

        JSONArray sites = hu.optJSONArray("sites");
        StringBuilder sb = new StringBuilder();
        if (sites != null) {
            int shown = 0;
            for (int i = 0; i < sites.length() && shown < 8; i++) {
                JSONObject s = sites.optJSONObject(i);
                if (s == null) continue;
                if (s.optInt("from", 0) == s.optInt("to", 0)) continue;
                if (sb.length() > 0) sb.append('\n');
                sb.append(String.format(Locale.US, "%s  %-5s  %4d → %d", s.optString("new", ""), s.optString("kind", ""), s.optInt("from", 0), s.optInt("to", 0)));
                shown++;
            }
            if (sb.length() == 0 && "patched".equals(binary)) {
                sb.append("All three 720P profiles already emit 1920×720.");
            } else if (sb.length() > 0) {
                sb.append("\nword values are ARM64 MOVZ instructions inside RemoteUI");
            }
        }
        if (sb.length() == 0) {
            sb.append(binary.equals("unsupported") ? "No matching 720P switch anchor in this RemoteUI build." : "No pending binary changes.");
        }
        huSites.setText(sb.toString());
        huSites.setVisibility(View.VISIBLE);
    }

    private void appendIf(StringBuilder sb, String key, String val) {
        if (val == null || val.isEmpty()) return;
        if (sb.length() > 0) sb.append(" · ");
        sb.append(key).append(' ').append(val);
    }

    private void renderApply(JSONObject st) {
        boolean busy = st.optBoolean("busy", false);
        boolean root = st.optBoolean("root", false) && st.optBoolean("session", false);
        String applied = st.optString("applied", "none");
        boolean canRevert = st.optBoolean("can_revert", false);
        JSONObject hu = st.optJSONObject("hu");
        String binary = hu == null ? "unknown" : hu.optString("binary_state", "unknown");
        boolean supported = !"unsupported".equals(binary);
        String stage = st.optString("stage", "idle");
        boolean writing = "applying".equals(stage) || "reverting".equals(stage);

        if (!root && "none".equals(applied)) {
            applyCard.setVisibility(View.GONE);
            return;
        }
        applyCard.setVisibility(View.VISIBLE);

        String hint;
        if ("test".equals(applied)) {
            hint = root
                    ? "Test patch is active. Restore phone USB, plug the phone in normally and verify Android Auto on the car screen. Then reconnect and choose Make permanent."
                    : "Test patch is active on the car. Restore phone USB, plug in normally and check Android Auto. To keep it, start another car session and choose Make permanent.";
        } else if ("persist".equals(applied)) {
            hint = "The permanent patch is installed. Restore phone USB and reconnect for normal Android Auto. Revert is available any time from a new car session.";
        } else if ("unknown".equals(applied)) {
            hint = "The head unit has non-stock RemoteUI or Android Auto config, but it does not match a clean patch this helper recognises. Inspect before changing; Revert restores the backup if one exists.";
        } else if (!root) {
            hint = "Start a car session again to apply, keep or revert fullscreen.";
        } else if (!supported) {
            hint = "This RemoteUI build is not recognised, so the helper will not patch it blind. You can still inspect the car and restore phone USB.";
        } else {
            hint = "Test first. The test is non-persistent and can be reverted; make it permanent only after Android Auto fills the 1920 × 720 display with round icons and accurate touches.";
        }
        applyHint.setText(hint);

        boolean showTest = root && "none".equals(applied) && supported;
        boolean showPersist = root && ("none".equals(applied) || "test".equals(applied)) && supported;
        boolean showRevert = root && canRevert;

        testBtn.setVisibility(showTest ? View.VISIBLE : View.GONE);
        persistBtn.setVisibility(showPersist ? View.VISIBLE : View.GONE);
        revertBtn.setVisibility(showRevert ? View.VISIBLE : View.GONE);

        Ui.enableButton(testBtn, !busy && !writing && showTest);
        Ui.enableButton(persistBtn, !busy && !writing && showPersist);
        Ui.enableButton(revertBtn, !busy && !writing && showRevert);

        if ("persist".equals(applied)) {
            persistBtn.setText("Permanent patch installed");
        } else if ("test".equals(applied)) {
            persistBtn.setText("Make permanent");
        } else {
            persistBtn.setText("Make permanent");
        }
    }

    private void renderTune(JSONObject st) {
        if (tuneCard == null) return;
        tuneCard.setVisibility(View.VISIBLE);
        boolean root = st.optBoolean("root", false) && st.optBoolean("session", false);
        boolean busy = st.optBoolean("busy", false);
        String stage = st.optString("stage", "idle");
        boolean writing = "applying".equals(stage) || "reverting".equals(stage) || "tuning".equals(stage);
        JSONObject tune = st.optJSONObject("tune");
        String touch = tune == null ? "stock" : tune.optString("touch_mode", "stock");
        boolean aac = tune != null && tune.optBoolean("aac", false);
        String density = tune == null ? "normal" : tune.optString("density", "normal");

        touchBtn.setText("Touch geometry: " + ("display".equals(touch) ? "1920×720 (match display)" : "1280×720 (stock)"));
        aacBtn.setText("AAC audio: " + (aac ? "On" : "Off"));
        String[] keys = {"compact", "normal", "large"};
        String[] labels = {"Compact", "Normal", "Large"};
        for (int i = 0; i < 3; i++) {
            boolean selected = keys[i].equals(density);
            densityBtns[i].setText((selected ? "✓ " : "") + labels[i]);
            densityBtns[i].setTextColor(selected ? Ui.TEAL : Ui.TEXT);
        }

        boolean can = root && !busy && !writing;
        Ui.enableButton(touchBtn, can);
        Ui.enableButton(aacBtn, can);
        for (TextView b : densityBtns) Ui.enableButton(b, can);

        if (!root) {
            tuneHint.setText("Start a car session to change tuning. Each change writes the AA config, restarts RemoteUI, and restores the previous values if RemoteUI does not stay active.");
        } else {
            tuneHint.setText("Changes write to the AA config, restart RemoteUI, and the previous values are restored automatically if RemoteUI does not stay active.");
        }
    }

    private void renderRecon(JSONObject st) {
        if (reconCard == null) return;
        reconCard.setVisibility(View.VISIBLE);
        boolean root = st.optBoolean("root", false) && st.optBoolean("session", false);
        boolean busy = st.optBoolean("busy", false);
        JSONObject recon = st.optJSONObject("recon");
        boolean running = recon != null && recon.optBoolean("running", false);
        StringBuilder sb = new StringBuilder();
        if (recon != null) {
            JSONArray secs = recon.optJSONArray("sections");
            if (secs != null) {
                for (int i = 0; i < secs.length(); i++) {
                    JSONObject sec = secs.optJSONObject(i);
                    if (sec == null) continue;
                    if (sb.length() > 0) sb.append("\n\n");
                    sb.append("===== ").append(sec.optString("name", "section")).append(" =====\n");
                    sb.append(sec.optString("output", ""));
                }
            }
            String err = recon.optString("error", "");
            if (!err.isEmpty()) {
                if (sb.length() > 0) sb.append("\n\n");
                sb.append("Error: ").append(err);
            }
        }
        if (running) {
            reconHint.setText("Running read-only reconnaissance…");
            if (sb.length() == 0) sb.append("Collecting a read-only snapshot of the head unit…");
            reconOutput.setText(sb.toString());
        } else if (sb.length() == 0) {
            reconHint.setText(root
                    ? "Run a read-only snapshot of the head unit while connected. Nothing is written, restarted or changed."
                    : "Start a car session to run reconnaissance. Nothing is written, restarted or changed.");
            reconOutput.setText("No reconnaissance yet.\n\nThis will inspect the head unit's Linux side, network/CAN hints, processes, systemd services, mounts and config directory listings — all read-only.");
        } else {
            reconHint.setText("Last run: read-only snapshot. Nothing on the head unit was changed.");
            reconOutput.setText(sb.toString());
        }
        lastReconText = (!running && sb.length() > 0) ? sb.toString() : "";
        boolean canRun = root && !busy && !running;
        Ui.enableButton(reconRunBtn, canRun);
        Ui.enableButton(reconCopyBtn, !running && !lastReconText.isEmpty());
        reconRunBtn.setText(running ? "Running reconnaissance…" : "Run reconnaissance");
    }

    private void renderLogs(JSONObject st) {
        JSONArray logs = st.optJSONArray("logs");
        if (logs == null || logs.length() == 0) {
            logText.setText("No log lines yet.");
            lastLogSignature = "";
            return;
        }
        StringBuilder sb = new StringBuilder();
        String sig = "";
        for (int i = 0; i < logs.length(); i++) {
            JSONObject e = logs.optJSONObject(i);
            if (e == null) continue;
            String t = e.optString("t", "");
            String m = e.optString("m", "");
            if (sb.length() > 0) sb.append('\n');
            sb.append(t).append("  ").append(m);
            sig = t + m;
        }
        logText.setText(sb.toString());
        if (!sig.equals(lastLogSignature)) {
            lastLogSignature = sig;
            logScroll.post(() -> logScroll.fullScroll(View.FOCUS_DOWN));
        }
    }

    // ------------------------------------------------------------------ dialogs

    private interface Action {
        void run();
    }

    private void confirm(String title, String message, String positive, Action action) {
        new AlertDialog.Builder(this)
                .setTitle(title)
                .setMessage(message)
                .setNegativeButton("Cancel", null)
                .setPositiveButton(positive, (d, w) -> action.run())
                .show();
    }

    private void showHelp() {
        String msg = "One-time setup (from the project folder on your Mac):\n\n"
                + "    tools/install.sh\n\n"
                + "That builds the APK and root helper, installs the app, pushes the helper to /data/local/tmp/ntg6d and starts it over ADB.\n\n"
                + "After a phone reboot the helper stops. Run tools/start-helper.sh (or the ADB command in the card) to start it again. The phone must be in adb root mode; LineageOS userdebug builds provide this with 'adb root'.\n\n"
                + "In the car: press Start car session while the phone is unplugged, then plug it into the media USB port. The helper switches the phone into a USB NCM gadget and talks to the head unit at 192.168.42.1. Only use this on a car you own.";
        AlertDialog d = new AlertDialog.Builder(this)
                .setTitle("How the helper works")
                .setMessage(msg)
                .setPositiveButton("Copy start command", (dd, w) -> {
                    ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
                    cm.setPrimaryClip(ClipData.newPlainText("NTG6 helper command", helperCommand()));
                    toast("Command copied");
                })
                .setNegativeButton("Close", null)
                .show();
    }
}
