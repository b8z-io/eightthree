package dev.andybates.eightthree;

import android.content.Context;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.graphics.drawable.StateListDrawable;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Small programmatic UI toolkit: the app deliberately has no AndroidX/Compose dependency. */
final class Ui {
    static final int BG = Color.parseColor("#070A0F");
    static final int SURFACE = Color.parseColor("#10151E");
    static final int SURFACE_2 = Color.parseColor("#161D29");
    static final int SURFACE_3 = Color.parseColor("#1D2634");
    static final int STROKE = Color.parseColor("#263141");
    static final int TEXT = Color.parseColor("#F2F5F9");
    static final int MUTED = Color.parseColor("#8B98AA");
    static final int DIM = Color.parseColor("#5F6C7E");
    static final int AMBER = Color.parseColor("#F5A623");
    static final int AMBER_DARK = Color.parseColor("#2A1D08");
    static final int TEAL = Color.parseColor("#4FD1C5");
    static final int TEAL_DARK = Color.parseColor("#0B2625");
    static final int GREEN = Color.parseColor("#39D39F");
    static final int GREEN_DARK = Color.parseColor("#0A2620");
    static final int RED = Color.parseColor("#FF6B6B");
    static final int RED_DARK = Color.parseColor("#2C1114");
    static final int BLACK = Color.parseColor("#080B10");

    private Ui() {}

    static int dp(Context c, float v) {
        return Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, v, c.getResources().getDisplayMetrics()));
    }

    static GradientDrawable round(int fill, float radiusDp, Context c, int strokeColor, float strokeDp) {
        GradientDrawable g = new GradientDrawable();
        g.setShape(GradientDrawable.RECTANGLE);
        g.setColor(fill);
        g.setCornerRadius(dp(c, radiusDp));
        if (strokeColor != 0) g.setStroke(dp(c, strokeDp), strokeColor);
        return g;
    }

    static GradientDrawable gradient(int top, int bottom, float radiusDp, Context c, int strokeColor) {
        GradientDrawable g = new GradientDrawable(GradientDrawable.Orientation.TOP_BOTTOM, new int[]{top, bottom});
        g.setShape(GradientDrawable.RECTANGLE);
        g.setCornerRadius(dp(c, radiusDp));
        if (strokeColor != 0) g.setStroke(dp(c, 1), strokeColor);
        return g;
    }

    static TextView text(Context c, String s, float sp, int color, boolean medium) {
        TextView t = new TextView(c);
        t.setText(s);
        t.setTextSize(TypedValue.COMPLEX_UNIT_SP, sp);
        t.setTextColor(color);
        t.setIncludeFontPadding(false);
        t.setLineSpacing(dp(c, 2), 1f);
        t.setTypeface(Typeface.create("sans-serif", medium ? Typeface.BOLD : Typeface.NORMAL));
        return t;
    }

    static TextView mono(Context c, String s, float sp, int color) {
        TextView t = text(c, s, sp, color, false);
        t.setTypeface(Typeface.create("monospace", Typeface.NORMAL));
        t.setLineSpacing(dp(c, 3), 1f);
        t.setTextIsSelectable(true);
        return t;
    }

    static TextView caption(Context c, String s) {
        TextView t = text(c, s, 11, MUTED, true);
        t.setLetterSpacing(0.12f);
        t.setAllCaps(true);
        return t;
    }

    static LinearLayout column(Context c) {
        LinearLayout l = new LinearLayout(c);
        l.setOrientation(LinearLayout.VERTICAL);
        return l;
    }

    static LinearLayout row(Context c) {
        LinearLayout l = new LinearLayout(c);
        l.setOrientation(LinearLayout.HORIZONTAL);
        l.setGravity(Gravity.CENTER_VERTICAL);
        return l;
    }

    static LinearLayout card(Context c) {
        LinearLayout l = column(c);
        l.setBackground(gradient(SURFACE, Color.parseColor("#0D121A"), 20, c, STROKE));
        int p = dp(c, 18);
        l.setPadding(p, p, p, p);
        return l;
    }

    static LinearLayout.LayoutParams lp(int w, int h) {
        return new LinearLayout.LayoutParams(w, h);
    }

    static LinearLayout.LayoutParams lpMatchWrap() {
        return new LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT);
    }

    static LinearLayout.LayoutParams lpWrapWrap() {
        return new LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT);
    }

    static LinearLayout.LayoutParams lpWeight(float w) {
        return new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, w);
    }

    static void margins(View v, int l, int t, int r, int b) {
        LinearLayout.LayoutParams p = (LinearLayout.LayoutParams) v.getLayoutParams();
        if (p == null) p = lpMatchWrap();
        p.setMargins(dp(v.getContext(), l), dp(v.getContext(), t), dp(v.getContext(), r), dp(v.getContext(), b));
        v.setLayoutParams(p);
    }

    static TextView badge(Context c, String s) {
        TextView t = text(c, s, 11, MUTED, true);
        t.setAllCaps(true);
        t.setLetterSpacing(0.08f);
        t.setGravity(Gravity.CENTER);
        t.setPadding(dp(c, 10), dp(c, 5), dp(c, 10), dp(c, 5));
        t.setBackground(round(SURFACE_2, 20, c, STROKE, 1));
        return t;
    }

    static void setBadge(TextView t, String text, int fg, int bg, int stroke) {
        Context c = t.getContext();
        t.setText(text);
        t.setTextColor(fg);
        t.setBackground(round(bg, 20, c, stroke, 1));
    }

    enum ButtonKind { PRIMARY, SECONDARY, DANGER, GHOST }

    /**
     * Text-view button with a ripple and disabled state. Using a TextView (instead of Button)
     * avoids the platform's default all-caps insets and keeps the layout identical on LineageOS.
     */
    static TextView button(Context c, String label, ButtonKind kind) {
        int fg, bg, pressed, stroke, strokeColor;
        switch (kind) {
            case PRIMARY:
                fg = BLACK; bg = AMBER; pressed = Color.parseColor("#D98F17"); stroke = 0; strokeColor = 0; break;
            case DANGER:
                fg = RED; bg = RED_DARK; pressed = Color.parseColor("#3B171B"); stroke = 1; strokeColor = Color.parseColor("#5A262B"); break;
            case GHOST:
                fg = MUTED; bg = Color.TRANSPARENT; pressed = SURFACE_2; stroke = 0; strokeColor = 0; break;
            default:
                fg = TEXT; bg = SURFACE_2; pressed = SURFACE_3; stroke = 1; strokeColor = STROKE; break;
        }
        StateListDrawable states = new StateListDrawable();
        states.addState(new int[]{-android.R.attr.state_enabled}, round(SURFACE_2, 14, c, STROKE, 1));
        states.addState(new int[]{android.R.attr.state_pressed}, round(pressed, 14, c, strokeColor, stroke));
        states.addState(new int[]{}, round(bg, 14, c, strokeColor, stroke));

        TextView t = text(c, label, 14, fg, true);
        t.setGravity(Gravity.CENTER);
        t.setMinHeight(dp(c, 48));
        t.setPadding(dp(c, 14), dp(c, 12), dp(c, 14), dp(c, 12));
        t.setClickable(true);
        t.setFocusable(true);
        t.setBackground(new RippleDrawable(ColorStateList.valueOf(Color.argb(50, 255, 255, 255)), states, null));
        t.setTag(kind);
        return t;
    }

    static void enableButton(TextView b, boolean enabled) {
        b.setEnabled(enabled);
        b.setAlpha(enabled ? 1f : 0.38f);
    }

    static View divider(Context c) {
        View v = new View(c);
        v.setBackgroundColor(STROKE);
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, Math.max(1, dp(c, 0.7f)));
        v.setLayoutParams(p);
        return v;
    }

    static View dot(Context c, int color, int sizeDp) {
        View v = new View(c);
        GradientDrawable g = new GradientDrawable();
        g.setShape(GradientDrawable.OVAL);
        g.setColor(color);
        v.setBackground(g);
        v.setLayoutParams(new LinearLayout.LayoutParams(dp(c, sizeDp), dp(c, sizeDp)));
        return v;
    }

    static void setDot(View dot, int color) {
        GradientDrawable g = new GradientDrawable();
        g.setShape(GradientDrawable.OVAL);
        g.setColor(color);
        dot.setBackground(g);
    }
}
