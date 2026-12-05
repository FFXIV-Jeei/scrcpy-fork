# scrcpy fork - окно интерфейса (WPF). Этап 6.
# Этот скрипт вшит в Setup.exe и запускается движком (Go) скрытым процессом PowerShell.
# Окно только показывает состояние и отправляет команды движку по локальному каналу 127.0.0.1.
param(
    [int]$Port,
    [string]$Token,
    [string]$Exe
)

$ErrorActionPreference = 'Stop'
$script:Base = "http://127.0.0.1:$Port"

# ---------------------------------------------------------------- связь с движком

function Invoke-Api {
    param([string]$Method, [string]$Path, [string]$Body)
    $req = [System.Net.HttpWebRequest]::Create($script:Base + $Path)
    $req.Method = $Method
    $req.Timeout = 2500
    $req.ReadWriteTimeout = 2500
    $req.Proxy = $null
    $req.Headers.Add('X-Token', $Token)
    if ($Body) {
        $bytes = [System.Text.Encoding]::UTF8.GetBytes($Body)
        $req.ContentType = 'application/json; charset=utf-8'
        $req.ContentLength = $bytes.Length
        $rs = $req.GetRequestStream()
        $rs.Write($bytes, 0, $bytes.Length)
        $rs.Close()
    }
    $resp = $req.GetResponse()
    $sr = New-Object System.IO.StreamReader($resp.GetResponseStream(), [System.Text.Encoding]::UTF8)
    $text = $sr.ReadToEnd()
    $sr.Close()
    $resp.Close()
    return $text
}

function Send-Cmd {
    param($Obj)
    try {
        $json = $Obj | ConvertTo-Json -Compress -Depth 5
        [void](Invoke-Api 'POST' '/cmd' $json)
        return $true
    } catch {
        return $false
    }
}

function Stop-WithError {
    param([string]$Msg)
    [void](Send-Cmd @{ cmd = 'uierror'; msg = $Msg })
    exit 1
}

try {

Add-Type -AssemblyName PresentationFramework, PresentationCore, WindowsBase, System.Xaml
Add-Type -AssemblyName System.Windows.Forms, System.Drawing

# ---------------------------------------------------------------- графика космоса (C#)
# Рисование звёзд, чёрной дыры, планеты и станции вынесено в C#: PowerShell слишком медленный для 60 кадров/с.

$cs = @'
using System;
using System.Windows;
using System.Windows.Media;

namespace ScrcpyUi
{
    public class SpaceView : FrameworkElement
    {
        // ---- настройки (выставляет PowerShell)
        public Color HoleColor = Color.FromRgb(255, 138, 30);
        public double Brightness = 1.0;
        public bool ShowStation = true;
        public bool ShowPlanet = true;
        public bool ShowShooting = true;
        public bool Connected = false;
        public bool Busy = false;
        public bool Hover = false;
        public bool Running = true;
        public double HoleX = 650, HoleY = 215, CoreR = 58;
        public double StationX = 830, StationY = 88;
        public double CornerRadius = 19;

        int starCount = 260;
        public int StarCount
        {
            get { return starCount; }
            set
            {
                int v = Math.Max(0, Math.Min(1200, value));
                if (v != starCount) { starCount = v; BuildStars(); }
            }
        }

        // 0 - ядро (звезда), 1 - коллапс, 2 - чёрная дыра, 3 - испарение
        public int Phase
        {
            get
            {
                if (Connected) { return prog >= 1.0 ? 2 : 1; }
                return prog <= 0.0 ? 0 : 3;
            }
        }

        readonly DrawingVisual dv = new DrawingVisual();
        readonly System.Diagnostics.Stopwatch sw = new System.Diagnostics.Stopwatch();
        readonly Random rnd = new Random();
        bool hooked = false;
        double last = 0;
        double T = 0;
        double prog = 0;
        double planetAng = 0.6;

        float[] sx, sy, sr, sph, ssp, sdr;
        byte[] stint;

        // частицы диска
        const int PN = 46;
        double[] pa = new double[PN];
        double[] pr = new double[PN];
        double[] pw = new double[PN];
        double[] pz = new double[PN];

        // «кратеры» ядра: u, v, размер
        static readonly double[,] craters = new double[,] {
            { -0.65, -0.35, 0.16 }, { 0.10, -0.55, 0.12 }, { 0.55, 0.05, 0.19 }, { -0.20, 0.30, 0.14 },
            { 0.80, -0.30, 0.10 }, { -0.85, 0.40, 0.11 }, { 0.30, 0.62, 0.13 }, { -0.40, -0.72, 0.09 }, { 0.05, 0.05, 0.08 }
        };

        // падающая звезда
        double nextShoot = 5;
        double shx, shy, shvx, shvy, shAge = -1;
        const double ShLife = 0.95;

        // кисти
        bool brushesBuilt = false;
        Color builtFor;
        Brush[] starBr = new Brush[3 * 16];

        public SpaceView()
        {
            IsHitTestVisible = false;
            AddVisualChild(dv);
            Random r0 = new Random(777);
            for (int i = 0; i < PN; i++)
            {
                pa[i] = r0.NextDouble() * Math.PI * 2;
                pr[i] = 0.72 + r0.NextDouble() * 0.5;
                pw[i] = (0.35 + r0.NextDouble() * 0.9) / pr[i];
                pz[i] = 0.8 + r0.NextDouble() * 1.6;
            }
            BuildStars();
            Loaded += delegate { Hook(); };
            Unloaded += delegate { Unhook(); };
        }

        protected override int VisualChildrenCount { get { return 1; } }
        protected override Visual GetVisualChild(int index) { return dv; }

        void Hook()
        {
            if (hooked) return;
            hooked = true;
            sw.Start();
            last = sw.Elapsed.TotalSeconds;
            CompositionTarget.Rendering += OnFrame;
        }

        void Unhook()
        {
            if (!hooked) return;
            hooked = false;
            CompositionTarget.Rendering -= OnFrame;
        }

        void OnFrame(object sender, EventArgs e)
        {
            double now = sw.Elapsed.TotalSeconds;
            double dt = now - last;
            last = now;
            if (dt > 0.1) dt = 0.1;
            if (!Running) return;
            Step(dt);
            using (DrawingContext dc = dv.RenderOpen())
            {
                Draw(dc);
            }
        }

        void BuildStars()
        {
            int n = starCount;
            sx = new float[n]; sy = new float[n]; sr = new float[n];
            sph = new float[n]; ssp = new float[n]; sdr = new float[n];
            stint = new byte[n];
            Random r = new Random(20260312);
            for (int i = 0; i < n; i++)
            {
                sx[i] = (float)r.NextDouble();
                sy[i] = (float)r.NextDouble();
                double q = r.NextDouble();
                sr[i] = (float)(0.35 + q * q * q * 1.5);
                sph[i] = (float)(r.NextDouble() * 6.28);
                ssp[i] = (float)(0.6 + r.NextDouble() * 2.4);
                sdr[i] = (float)(0.0003 + r.NextDouble() * 0.0016);
                double t = r.NextDouble();
                stint[i] = (byte)(t < 0.55 ? 0 : (t < 0.85 ? 1 : 2));
            }
        }

        // ---------------------------------------------------------------- вспомогательное

        static double Clamp01(double v) { return v < 0 ? 0 : (v > 1 ? 1 : v); }
        static double Ease(double t) { t = Clamp01(t); return t * t * (3 - 2 * t); }
        double Br(double a) { double v = a * Brightness; return v < 0 ? 0 : (v > 1 ? 1 : v); }

        static Color A(Color c, double a)
        {
            return Color.FromArgb((byte)(Clamp01(a) * 255), c.R, c.G, c.B);
        }

        static Color Mix(Color a, Color b, double t)
        {
            t = Clamp01(t);
            return Color.FromRgb((byte)(a.R + (b.R - a.R) * t), (byte)(a.G + (b.G - a.G) * t), (byte)(a.B + (b.B - a.B) * t));
        }

        static Brush Solid(Color c)
        {
            SolidColorBrush b = new SolidColorBrush(c);
            b.Freeze();
            return b;
        }

        static Pen MakePen(Brush b, double w)
        {
            Pen p = new Pen(b, w);
            p.LineJoin = PenLineJoin.Round;
            p.StartLineCap = PenLineCap.Round;
            p.EndLineCap = PenLineCap.Round;
            p.Freeze();
            return p;
        }

        void EnsureBrushes()
        {
            if (brushesBuilt && builtFor.Equals(HoleColor)) return;
            brushesBuilt = true;
            builtFor = HoleColor;
            Color[] tints = new Color[3];
            tints[0] = Color.FromRgb(222, 232, 255);
            tints[1] = Color.FromRgb(255, 222, 184);
            tints[2] = Mix(HoleColor, Colors.White, 0.55);
            for (int t = 0; t < 3; t++)
                for (int l = 0; l < 16; l++)
                    starBr[t * 16 + l] = Solid(A(tints[t], l / 15.0));
        }

        void Glow(DrawingContext dc, Point c, double r, Color col, double alpha)
        {
            if (alpha <= 0.003 || r <= 0.5) return;
            RadialGradientBrush g = new RadialGradientBrush();
            g.GradientStops.Add(new GradientStop(A(col, alpha), 0.0));
            g.GradientStops.Add(new GradientStop(A(col, alpha * 0.42), 0.4));
            g.GradientStops.Add(new GradientStop(A(col, 0.0), 1.0));
            g.Freeze();
            dc.DrawEllipse(g, null, c, r, r);
        }

        LinearGradientBrush Beam(Color col, double mul, double x0, double x1, double y)
        {
            LinearGradientBrush b = new LinearGradientBrush();
            b.MappingMode = BrushMappingMode.Absolute;
            b.StartPoint = new Point(x0, y);
            b.EndPoint = new Point(x1, y);
            b.GradientStops.Add(new GradientStop(A(col, 0.0), 0.0));
            b.GradientStops.Add(new GradientStop(A(col, 0.70 * mul), 0.14));
            b.GradientStops.Add(new GradientStop(A(col, 0.50 * mul), 0.38));
            b.GradientStops.Add(new GradientStop(A(col, 1.00 * mul), 0.66));
            b.GradientStops.Add(new GradientStop(A(col, 0.78 * mul), 0.88));
            b.GradientStops.Add(new GradientStop(A(col, 0.0), 1.0));
            b.Freeze();
            return b;
        }

        // ---------------------------------------------------------------- анимация

        void Step(double dt)
        {
            T += dt;
            double speed = 1.0 / 1.9;
            if (Connected) prog = Math.Min(1.0, prog + dt * speed);
            else prog = Math.Max(0.0, prog - dt * speed);
            planetAng += dt * 0.46;
            for (int i = 0; i < PN; i++) pa[i] += dt * pw[i];

            double W = ActualWidth, H = ActualHeight;
            if (ShowShooting && W > 50)
            {
                nextShoot -= dt;
                if (nextShoot <= 0 && shAge < 0)
                {
                    double ang = (24 + rnd.NextDouble() * 16) * Math.PI / 180.0;
                    double sp = 760;
                    shx = W * (0.45 + 0.5 * rnd.NextDouble());
                    shy = H * (0.02 + 0.28 * rnd.NextDouble());
                    shvx = -Math.Cos(ang) * sp;
                    shvy = Math.Sin(ang) * sp;
                    shAge = 0;
                    nextShoot = 6 + rnd.NextDouble() * 9;
                }
            }
            if (shAge >= 0)
            {
                shAge += dt;
                if (shAge > ShLife) shAge = -1;
            }
        }

        // ---------------------------------------------------------------- рисование

        void Draw(DrawingContext dc)
        {
            double W = ActualWidth, H = ActualHeight;
            if (W < 10 || H < 10) return;
            dc.PushClip(new RectangleGeometry(new Rect(0, 0, W, H), CornerRadius, CornerRadius));
            EnsureBrushes();
            Point c = new Point(HoleX, HoleY);
            double k = Ease(prog);
            Glow(dc, c, CoreR * 6.0, HoleColor, Br(0.10 + 0.10 * k));
            DrawStars(dc, W, H);
            if (ShowStation) DrawStation(dc);
            DrawShooting(dc);
            DrawCore(dc, c);
            dc.Pop();
        }

        void DrawStars(DrawingContext dc, double W, double H)
        {
            for (int i = 0; i < starCount; i++)
            {
                double x = (sx[i] + T * sdr[i]) % 1.0;
                double px = x * W;
                double py = sy[i] * H;
                double tw = 0.55 + 0.45 * Math.Sin(T * ssp[i] + sph[i]);
                double al = Br(tw * (0.35 + 0.65 * (sr[i] / 1.85)));
                int lv = (int)(al * 15 + 0.5);
                if (lv <= 0) continue;
                if (lv > 15) lv = 15;
                Brush b = starBr[stint[i] * 16 + lv];
                double r = sr[i];
                dc.DrawEllipse(b, null, new Point(px, py), r, r);
                if (r > 1.3 && lv > 6)
                {
                    dc.DrawRectangle(b, null, new Rect(px - r * 3.2, py - 0.35, r * 6.4, 0.7));
                    dc.DrawRectangle(b, null, new Rect(px - 0.35, py - r * 3.2, 0.7, r * 6.4));
                }
            }
        }

        void Panel(DrawingContext dc, double x, double y, double w, double h, Brush fill, Pen line)
        {
            dc.DrawRectangle(fill, line, new Rect(x, y, w, h));
            for (int i = 1; i < 4; i++)
                dc.DrawLine(line, new Point(x + w * i / 4.0, y), new Point(x + w * i / 4.0, y + h));
            dc.DrawLine(line, new Point(x, y + h / 2), new Point(x + w, y + h / 2));
        }

        void DrawStation(DrawingContext dc)
        {
            double sway = Math.Sin(T * 0.35) * 3.0;
            double bob = Math.Sin(T * 0.5) * 2.5;
            Color light = Mix(HoleColor, Colors.White, 0.38);
            Color dark = Mix(HoleColor, Colors.Black, 0.68);
            Color panelC = Mix(HoleColor, Colors.Black, 0.84);
            Pen grid = MakePen(Solid(A(Mix(HoleColor, Colors.White, 0.2), 0.75)), 0.8);
            Pen edge = MakePen(Solid(A(light, 0.9)), 1.0);
            Brush panelB = Solid(panelC);
            LinearGradientBrush body = new LinearGradientBrush(light, dark, 90.0);
            body.Freeze();

            dc.PushTransform(new TranslateTransform(StationX, StationY + bob));
            dc.PushTransform(new RotateTransform(-22 + sway));
            dc.PushOpacity(Math.Min(1.0, 0.95 * Brightness));

            dc.DrawRectangle(Solid(dark), null, new Rect(-90, -1.6, 180, 3.2));
            Panel(dc, -92, -32, 36, 27, panelB, grid);
            Panel(dc, -92, 5, 36, 27, panelB, grid);
            Panel(dc, 56, -32, 36, 27, panelB, grid);
            Panel(dc, 56, 5, 36, 27, panelB, grid);
            dc.DrawRoundedRectangle(body, edge, new Rect(-27, -9, 54, 18), 5, 5);
            dc.DrawRoundedRectangle(body, edge, new Rect(-9, -20, 18, 40), 4, 4);
            dc.DrawLine(edge, new Point(0, -20), new Point(0, -36));
            dc.DrawEllipse(null, edge, new Point(0, -38), 4.5, 4.5);
            double blink = 0.35 + 0.65 * (Math.Sin(T * 3.0) > 0 ? 1.0 : 0.0);
            dc.DrawEllipse(Solid(A(Colors.White, Br(blink))), null, new Point(24, 0), 1.7, 1.7);
            dc.DrawEllipse(Solid(A(light, Br(0.7))), null, new Point(-18, 0), 1.3, 1.3);

            dc.Pop();
            dc.Pop();
            dc.Pop();
        }

        void DrawShooting(DrawingContext dc)
        {
            if (shAge < 0) return;
            double sp = Math.Sqrt(shvx * shvx + shvy * shvy);
            Point head = new Point(shx + shvx * shAge, shy + shvy * shAge);
            double len = 150;
            Point tail = new Point(head.X - shvx / sp * len, head.Y - shvy / sp * len);
            double fade = Math.Sin(Math.PI * Clamp01(shAge / ShLife));
            LinearGradientBrush g = new LinearGradientBrush();
            g.MappingMode = BrushMappingMode.Absolute;
            g.StartPoint = tail;
            g.EndPoint = head;
            g.GradientStops.Add(new GradientStop(A(Colors.White, 0.0), 0.0));
            g.GradientStops.Add(new GradientStop(A(Mix(HoleColor, Colors.White, 0.7), Br(0.95 * fade)), 1.0));
            g.Freeze();
            dc.DrawLine(MakePen(g, 1.7), tail, head);
        }

        // ядро-звезда и чёрная дыра
        void DrawCore(DrawingContext dc, Point c)
        {
            double starS = 1.0 - Ease(prog / 0.6);
            double holeS = Ease((prog - 0.4) / 0.6);
            double flash = Math.Sin(Math.PI * Clamp01((prog - 0.28) / 0.44));
            double hov = Hover ? 1.0 : 0.0;

            if (starS > 0.002)
            {
                double pulse = 1.0 + 0.012 * Math.Sin(T * 2.0);
                double r = CoreR * (0.16 + 0.84 * starS) * (1.0 + 0.04 * hov) * pulse;
                DrawStarCore(dc, c, r, starS);
            }
            if (flash > 0.01)
            {
                Glow(dc, c, CoreR * (1.2 + 1.6 * flash), Colors.White, Br(0.85 * flash));
            }
            if (holeS > 0.002) DrawHole(dc, c, holeS);

            if (Busy)
            {
                double r = CoreR * 1.6;
                DashStyle ds = new DashStyle(new double[] { 2.2, 4.2 }, T * 10.0);
                Pen p = new Pen(Solid(A(Mix(HoleColor, Colors.White, 0.5), Br(0.9))), 3.0);
                p.DashStyle = ds;
                p.DashCap = PenLineCap.Round;
                dc.DrawEllipse(null, p, c, r, r);
            }
        }

        void DrawStarCore(DrawingContext dc, Point c, double r, double starS)
        {
            double heat = 1.0 - starS;
            Glow(dc, c, r * 2.5, HoleColor, Br(0.40 + 0.22 * (Hover ? 1 : 0) + 0.5 * heat));

            Color baseC = Mix(HoleColor, Colors.White, 0.55 * heat);
            RadialGradientBrush sphere = new RadialGradientBrush();
            sphere.GradientOrigin = new Point(0.34, 0.30);
            sphere.Center = new Point(0.5, 0.5);
            sphere.RadiusX = 0.62; sphere.RadiusY = 0.62;
            sphere.GradientStops.Add(new GradientStop(Mix(baseC, Colors.White, 0.40), 0.0));
            sphere.GradientStops.Add(new GradientStop(baseC, 0.42));
            sphere.GradientStops.Add(new GradientStop(Mix(baseC, Colors.Black, 0.60), 0.84));
            sphere.GradientStops.Add(new GradientStop(Mix(baseC, Colors.Black, 0.86), 1.0));
            sphere.Freeze();
            dc.DrawEllipse(Brushes.Black, null, c, r, r);
            dc.DrawEllipse(sphere, null, c, r, r);

            dc.PushClip(new EllipseGeometry(c, r, r));
            Brush spot = Solid(A(Mix(HoleColor, Colors.Black, 0.62), 0.38));
            for (int i = 0; i < craters.GetLength(0); i++)
            {
                double u = ((craters[i, 0] + T * 0.04 + 1.0) % 2.0) - 1.0;
                double v = craters[i, 1];
                if (Math.Abs(u) > 0.93) continue;
                double s = craters[i, 2] * r;
                double sq = 1.0 - Math.Abs(u) * 0.55;
                dc.DrawEllipse(spot, null, new Point(c.X + u * r, c.Y + v * r), s * sq * 1.15, s);
            }
            Brush band = Solid(A(Mix(HoleColor, Colors.Black, 0.55), 0.14));
            dc.DrawEllipse(band, null, new Point(c.X, c.Y - 0.30 * r), r * 0.95, r * 0.06);
            dc.DrawEllipse(band, null, new Point(c.X, c.Y + 0.18 * r), r * 0.98, r * 0.05);
            dc.DrawEllipse(band, null, new Point(c.X, c.Y + 0.52 * r), r * 0.80, r * 0.05);
            RadialGradientBrush shade = new RadialGradientBrush();
            shade.GradientOrigin = new Point(0.30, 0.28);
            shade.Center = new Point(0.5, 0.5);
            shade.RadiusX = 0.62; shade.RadiusY = 0.62;
            shade.GradientStops.Add(new GradientStop(A(Colors.Black, 0.0), 0.0));
            shade.GradientStops.Add(new GradientStop(A(Colors.Black, 0.0), 0.50));
            shade.GradientStops.Add(new GradientStop(A(Colors.Black, 0.66), 1.0));
            shade.Freeze();
            dc.DrawEllipse(shade, null, c, r, r);
            dc.Pop();

            dc.DrawEllipse(null, MakePen(Solid(A(Mix(HoleColor, Colors.White, 0.6), 0.40)), 1.2), c, r, r);
            double cr = r * 0.12;
            dc.DrawEllipse(Brushes.Black, MakePen(Solid(A(Mix(HoleColor, Colors.White, 0.7), 0.85)), 1.2), c, cr, cr);
        }

        void DiskStrokes(DrawingContext dc, Geometry g, Point c, double a, double R, double s)
        {
            double m = Br(s);
            double x0 = c.X - a, x1 = c.X + a;
            dc.DrawGeometry(null, MakePen(Beam(HoleColor, 0.16 * m, x0, x1, c.Y), R * 0.34), g);
            dc.DrawGeometry(null, MakePen(Beam(Mix(HoleColor, Colors.White, 0.15), 0.34 * m, x0, x1, c.Y), R * 0.20), g);
            dc.DrawGeometry(null, MakePen(Beam(Mix(HoleColor, Colors.White, 0.45), 0.68 * m, x0, x1, c.Y), R * 0.10), g);
            dc.DrawGeometry(null, MakePen(Beam(Mix(HoleColor, Colors.White, 0.85), 0.98 * m, x0, x1, c.Y), Math.Max(1.2, R * 0.035)), g);
        }

        static Geometry FrontArc(Point c, double a, double b)
        {
            StreamGeometry sg = new StreamGeometry();
            using (StreamGeometryContext ctx = sg.Open())
            {
                ctx.BeginFigure(new Point(c.X - a, c.Y), false, false);
                ctx.ArcTo(new Point(c.X, c.Y + b), new Size(a, b), 0, false, SweepDirection.Counterclockwise, true, true);
                ctx.ArcTo(new Point(c.X + a, c.Y), new Size(a, b), 0, false, SweepDirection.Counterclockwise, true, true);
            }
            sg.Freeze();
            return sg;
        }

        static Geometry TopHalo(Point c, double r)
        {
            double a0 = 200.0 * Math.PI / 180.0, a1 = 340.0 * Math.PI / 180.0;
            StreamGeometry sg = new StreamGeometry();
            using (StreamGeometryContext ctx = sg.Open())
            {
                ctx.BeginFigure(new Point(c.X + r * Math.Cos(a0), c.Y + r * Math.Sin(a0)), false, false);
                ctx.ArcTo(new Point(c.X + r * Math.Cos(a1), c.Y + r * Math.Sin(a1)), new Size(r, r), 0, false, SweepDirection.Clockwise, true, true);
            }
            sg.Freeze();
            return sg;
        }

        void DrawParticles(DrawingContext dc, Point c, double a, double b, double s, bool front)
        {
            Color col = Mix(HoleColor, Colors.White, 0.5);
            for (int i = 0; i < PN; i++)
            {
                double sn = Math.Sin(pa[i]);
                bool isFront = sn > 0;
                if (isFront != front) continue;
                double x = c.X + a * pr[i] * Math.Cos(pa[i]);
                double y = c.Y + b * pr[i] * sn * (0.9 + 0.2 * pr[i]);
                double al = Br(s * (isFront ? 0.9 : 0.55));
                dc.DrawEllipse(Solid(A(col, al)), null, new Point(x, y), pz[i] * 0.8, pz[i] * 0.8);
            }
        }

        void DrawPlanet(DrawingContext dc, Point c, double R, double s, bool front)
        {
            if (!ShowPlanet) return;
            double a2 = R * 3.55, b2 = R * 1.18;
            double th = planetAng;
            double sn = Math.Sin(th);
            if ((sn > 0) != front) return;
            double px = c.X + a2 * Math.Cos(th);
            double py = c.Y + b2 * sn;
            double pr2 = (9.5 + 3.2 * sn) * (0.4 + 0.6 * s);
            double dx = c.X - px, dy = c.Y - py;
            double len = Math.Sqrt(dx * dx + dy * dy);
            if (len < 1) len = 1;
            double ox = 0.5 + dx / len * 0.22, oy = 0.5 + dy / len * 0.22;
            Color pc = Mix(HoleColor, Colors.White, 0.12);
            RadialGradientBrush g = new RadialGradientBrush();
            g.GradientOrigin = new Point(ox, oy);
            g.Center = new Point(0.5, 0.5);
            g.RadiusX = 0.62; g.RadiusY = 0.62;
            g.GradientStops.Add(new GradientStop(Mix(pc, Colors.White, 0.45), 0.0));
            g.GradientStops.Add(new GradientStop(pc, 0.40));
            g.GradientStops.Add(new GradientStop(Mix(pc, Colors.Black, 0.82), 1.0));
            g.Freeze();
            Point pp = new Point(px, py);
            Glow(dc, pp, pr2 * 2.4, HoleColor, Br(0.28 * s));
            dc.PushOpacity(Clamp01(s * 1.4));
            dc.DrawEllipse(g, null, pp, pr2, pr2);
            dc.Pop();
        }

        void DrawHole(DrawingContext dc, Point c, double s)
        {
            double R = CoreR * s;
            double a = R * 2.85, b = R * 0.62;
            double tilt = -9.0;
            Glow(dc, c, R * 4.2, HoleColor, Br(0.34 * s));
            Glow(dc, c, R * 2.0, Mix(HoleColor, Colors.White, 0.3), Br(0.20 * s));

            // задняя часть диска, частицы и дальняя сторона орбиты планеты
            dc.PushTransform(new RotateTransform(tilt, c.X, c.Y));
            DrawParticles(dc, c, a, b, s, false);
            DrawPlanet(dc, c, R, s, false);
            DiskStrokes(dc, new EllipseGeometry(c, a, b), c, a, R, s);
            dc.Pop();

            // искажённое изображение задней стороны диска над дырой
            Geometry halo = TopHalo(c, R * 1.07);
            double hm = Br(s);
            dc.DrawGeometry(null, MakePen(Beam(HoleColor, 0.30 * hm, c.X - R, c.X + R, c.Y), R * 0.26), halo);
            dc.DrawGeometry(null, MakePen(Beam(Mix(HoleColor, Colors.White, 0.4), 0.70 * hm, c.X - R, c.X + R, c.Y), R * 0.10), halo);
            dc.DrawGeometry(null, MakePen(Beam(Mix(HoleColor, Colors.White, 0.85), 0.95 * hm, c.X - R, c.X + R, c.Y), Math.Max(1.2, R * 0.035)), halo);

            // сама дыра и фотонное кольцо
            dc.DrawEllipse(Brushes.Black, null, c, R, R);
            dc.DrawEllipse(null, MakePen(Solid(A(Mix(HoleColor, Colors.White, 0.35), Br(0.28 * s))), Math.Max(2.0, R * 0.12)), c, R * 1.03, R * 1.03);
            dc.DrawEllipse(null, MakePen(Solid(A(Mix(HoleColor, Colors.White, 0.85), Br(0.95 * s))), Math.Max(1.2, R * 0.04)), c, R * 1.0, R * 1.0);

            // передняя часть диска (проходит через нижнюю половину дыры), частицы и планета
            dc.PushTransform(new RotateTransform(tilt, c.X, c.Y));
            DiskStrokes(dc, FrontArc(c, a, b), c, a, R, s);
            DrawParticles(dc, c, a, b, s, true);
            DrawPlanet(dc, c, R, s, true);
            dc.Pop();
        }
    }
}
'@

$null = Add-Type -ReferencedAssemblies @('PresentationCore', 'PresentationFramework', 'WindowsBase', 'System.Xaml') -TypeDefinition $cs -Language CSharp

# ---------------------------------------------------------------- громкость звука телефона на ПК (Windows Core Audio)
# Громкость процесса scrcpy.exe в микшере Windows. Если этот блок не скомпилируется, окно работает без него.

$script:AudioOk = $false
try {
$csAudio = @'
using System;
using System.Runtime.InteropServices;

namespace ScrcpyUi
{
    [ComImport, Guid("BCDE0395-E52F-467C-8E3D-C4579291692E")]
    class MMDeviceEnumeratorCom { }

    [ComImport, Guid("A95664D2-9614-4F35-A746-DE8DB63617E6"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IMMDeviceEnumerator
    {
        int NotImpl1();
        [PreserveSig] int GetDefaultAudioEndpoint(int dataFlow, int role, out IMMDevice device);
    }

    [ComImport, Guid("D666063F-1587-4E43-81F1-B948E807363F"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IMMDevice
    {
        [PreserveSig] int Activate(ref Guid iid, int clsCtx, IntPtr activationParams, [MarshalAs(UnmanagedType.IUnknown)] out object iface);
    }

    [ComImport, Guid("77AA99A0-1BD6-484F-8BC7-2C654C9A9B6F"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IAudioSessionManager2
    {
        int NotImpl1();
        int NotImpl2();
        [PreserveSig] int GetSessionEnumerator(out IAudioSessionEnumerator sessionEnum);
    }

    [ComImport, Guid("E2F5BB11-0570-40CA-ACDD-3AA01277DEE8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IAudioSessionEnumerator
    {
        [PreserveSig] int GetCount(out int count);
        [PreserveSig] int GetSession(int index, out IAudioSessionControl2 session);
    }

    [ComImport, Guid("BFB7FF88-7239-4FC9-8FA2-07C950BE9C6D"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface IAudioSessionControl2
    {
        int NotImpl1();
        int NotImpl2();
        int NotImpl3();
        int NotImpl4();
        int NotImpl5();
        int NotImpl6();
        int NotImpl7();
        int NotImpl8();
        int NotImpl9();
        [PreserveSig] int GetSessionIdentifier([MarshalAs(UnmanagedType.LPWStr)] out string id);
        [PreserveSig] int GetSessionInstanceIdentifier([MarshalAs(UnmanagedType.LPWStr)] out string id);
        [PreserveSig] int GetProcessId(out int pid);
        [PreserveSig] int IsSystemSoundsSession();
        [PreserveSig] int SetDuckingPreference([MarshalAs(UnmanagedType.Bool)] bool optOut);
    }

    [ComImport, Guid("87CE5498-68D6-44E5-9215-6DA47EF883D8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    interface ISimpleAudioVolume
    {
        [PreserveSig] int SetMasterVolume(float level, ref Guid context);
        [PreserveSig] int GetMasterVolume(out float level);
        [PreserveSig] int SetMute([MarshalAs(UnmanagedType.Bool)] bool mute, ref Guid context);
        [PreserveSig] int GetMute([MarshalAs(UnmanagedType.Bool)] out bool mute);
    }

    public static class AudioCtl
    {
        // Возвращает, у скольких аудиосессий процесса pid изменена (или прочитана) громкость.
        static int Work(int pid, bool set, float level, out float current)
        {
            current = -1;
            int n = 0;
            IMMDeviceEnumerator en = null;
            IMMDevice dev = null;
            IAudioSessionManager2 mgr = null;
            IAudioSessionEnumerator se = null;
            try
            {
                en = (IMMDeviceEnumerator)(new MMDeviceEnumeratorCom());
                if (en.GetDefaultAudioEndpoint(0, 1, out dev) != 0 || dev == null) return 0;
                Guid iid = typeof(IAudioSessionManager2).GUID;
                object o;
                if (dev.Activate(ref iid, 23, IntPtr.Zero, out o) != 0 || o == null) return 0;
                mgr = (IAudioSessionManager2)o;
                if (mgr.GetSessionEnumerator(out se) != 0 || se == null) return 0;
                int count;
                se.GetCount(out count);
                for (int i = 0; i < count; i++)
                {
                    IAudioSessionControl2 c = null;
                    try
                    {
                        if (se.GetSession(i, out c) != 0 || c == null) continue;
                        int p;
                        if (c.GetProcessId(out p) != 0 || p != pid) continue;
                        ISimpleAudioVolume v = (ISimpleAudioVolume)c;
                        if (set)
                        {
                            Guid g = Guid.Empty;
                            v.SetMasterVolume(level, ref g);
                            n++;
                        }
                        else
                        {
                            float cur;
                            if (v.GetMasterVolume(out cur) == 0) { current = cur; n++; }
                        }
                    }
                    finally
                    {
                        if (c != null) Marshal.ReleaseComObject(c);
                    }
                }
            }
            catch (Exception)
            {
                return 0;
            }
            finally
            {
                if (se != null) Marshal.ReleaseComObject(se);
                if (mgr != null) Marshal.ReleaseComObject(mgr);
                if (dev != null) Marshal.ReleaseComObject(dev);
                if (en != null) Marshal.ReleaseComObject(en);
            }
            return n;
        }

        public static int SetVolume(int pid, float level)
        {
            float cur;
            if (level < 0) level = 0;
            if (level > 1) level = 1;
            return Work(pid, true, level, out cur);
        }

        public static float GetVolume(int pid)
        {
            float cur;
            Work(pid, false, 0, out cur);
            return cur;
        }
    }
}
'@
$null = Add-Type -TypeDefinition $csAudio -Language CSharp
$script:AudioOk = $true
} catch {
    $script:AudioOk = $false
}

# ---------------------------------------------------------------- разметка окна

$xaml = @'
<Window xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation"
        xmlns:x="http://schemas.microsoft.com/winfx/2006/xaml"
        Title="scrcpy fork" Width="960" Height="640"
        WindowStyle="None" AllowsTransparency="True" Background="Transparent"
        ResizeMode="CanMinimize" WindowStartupLocation="CenterScreen"
        UseLayoutRounding="True" SnapsToDevicePixels="True"
        FontFamily="Segoe UI" Foreground="#FFF5EDE4">
  <Window.Resources>
    <SolidColorBrush x:Key="Accent" Color="#FFFF8A1E"/>
    <SolidColorBrush x:Key="AccentSoft" Color="#33FF8A1E"/>
    <SolidColorBrush x:Key="AccentDim" Color="#80FF8A1E"/>
    <SolidColorBrush x:Key="OnAccent" Color="#FF1A0E04"/>
    <SolidColorBrush x:Key="Card" Color="#CC17110D"/>
    <SolidColorBrush x:Key="CardBorder" Color="#FF2E231B"/>
    <SolidColorBrush x:Key="TextDim" Color="#FFA3968B"/>

    <Style x:Key="IconBtn" TargetType="Button">
      <Setter Property="Width" Value="34"/>
      <Setter Property="Height" Value="28"/>
      <Setter Property="Background" Value="Transparent"/>
      <Setter Property="Foreground" Value="#FFC9BBAE"/>
      <Setter Property="BorderThickness" Value="0"/>
      <Setter Property="Cursor" Value="Hand"/>
      <Setter Property="FontSize" Value="14"/>
      <Setter Property="Template">
        <Setter.Value>
          <ControlTemplate TargetType="Button">
            <Border x:Name="bd" Background="{TemplateBinding Background}" CornerRadius="8">
              <ContentPresenter HorizontalAlignment="Center" VerticalAlignment="Center"/>
            </Border>
            <ControlTemplate.Triggers>
              <Trigger Property="IsMouseOver" Value="True">
                <Setter TargetName="bd" Property="Background" Value="#26FFFFFF"/>
                <Setter Property="Foreground" Value="#FFFFFFFF"/>
              </Trigger>
            </ControlTemplate.Triggers>
          </ControlTemplate>
        </Setter.Value>
      </Setter>
    </Style>

    <Style x:Key="PillBtn" TargetType="Button">
      <Setter Property="Foreground" Value="{DynamicResource OnAccent}"/>
      <Setter Property="Background" Value="{DynamicResource Accent}"/>
      <Setter Property="FontWeight" Value="SemiBold"/>
      <Setter Property="FontSize" Value="13"/>
      <Setter Property="Padding" Value="16,7"/>
      <Setter Property="Cursor" Value="Hand"/>
      <Setter Property="BorderThickness" Value="0"/>
      <Setter Property="Template">
        <Setter.Value>
          <ControlTemplate TargetType="Button">
            <Border x:Name="bd" Background="{TemplateBinding Background}" CornerRadius="10" Padding="{TemplateBinding Padding}">
              <ContentPresenter HorizontalAlignment="Center" VerticalAlignment="Center"/>
            </Border>
            <ControlTemplate.Triggers>
              <Trigger Property="IsMouseOver" Value="True">
                <Setter TargetName="bd" Property="Opacity" Value="0.86"/>
              </Trigger>
            </ControlTemplate.Triggers>
          </ControlTemplate>
        </Setter.Value>
      </Setter>
    </Style>

    <Style x:Key="OrangeSlider" TargetType="Slider">
      <Setter Property="Height" Value="24"/>
      <Setter Property="Template">
        <Setter.Value>
          <ControlTemplate TargetType="Slider">
            <Grid>
              <Border Height="4" CornerRadius="2" Background="#33FFFFFF" VerticalAlignment="Center"/>
              <Track x:Name="PART_Track">
                <Track.DecreaseRepeatButton>
                  <RepeatButton Command="Slider.DecreaseLarge">
                    <RepeatButton.Template>
                      <ControlTemplate TargetType="RepeatButton">
                        <Border Height="4" CornerRadius="2" Background="{DynamicResource Accent}" VerticalAlignment="Center"/>
                      </ControlTemplate>
                    </RepeatButton.Template>
                  </RepeatButton>
                </Track.DecreaseRepeatButton>
                <Track.IncreaseRepeatButton>
                  <RepeatButton Command="Slider.IncreaseLarge">
                    <RepeatButton.Template>
                      <ControlTemplate TargetType="RepeatButton">
                        <Border Height="24" Background="Transparent"/>
                      </ControlTemplate>
                    </RepeatButton.Template>
                  </RepeatButton>
                </Track.IncreaseRepeatButton>
                <Track.Thumb>
                  <Thumb>
                    <Thumb.Template>
                      <ControlTemplate TargetType="Thumb">
                        <Ellipse Width="18" Height="18" Fill="{DynamicResource Accent}" Stroke="#FFFFFFFF" StrokeThickness="2"/>
                      </ControlTemplate>
                    </Thumb.Template>
                  </Thumb>
                </Track.Thumb>
              </Track>
            </Grid>
          </ControlTemplate>
        </Setter.Value>
      </Setter>
    </Style>

    <Style x:Key="ThinScroll" TargetType="ScrollBar">
      <Setter Property="Width" Value="6"/>
      <Setter Property="Background" Value="Transparent"/>
      <Setter Property="Template">
        <Setter.Value>
          <ControlTemplate TargetType="ScrollBar">
            <Grid Background="Transparent" Width="6">
              <Track x:Name="PART_Track" IsDirectionReversed="True">
                <Track.DecreaseRepeatButton>
                  <RepeatButton Command="ScrollBar.PageUpCommand" Opacity="0" IsTabStop="False"/>
                </Track.DecreaseRepeatButton>
                <Track.IncreaseRepeatButton>
                  <RepeatButton Command="ScrollBar.PageDownCommand" Opacity="0" IsTabStop="False"/>
                </Track.IncreaseRepeatButton>
                <Track.Thumb>
                  <Thumb>
                    <Thumb.Template>
                      <ControlTemplate TargetType="Thumb">
                        <Border CornerRadius="3" Background="{DynamicResource AccentDim}"/>
                      </ControlTemplate>
                    </Thumb.Template>
                  </Thumb>
                </Track.Thumb>
              </Track>
            </Grid>
          </ControlTemplate>
        </Setter.Value>
      </Setter>
    </Style>

    <Style x:Key="InputText" TargetType="TextBox">
      <Setter Property="Background" Value="#FF1C140F"/>
      <Setter Property="Foreground" Value="#FFF5EDE4"/>
      <Setter Property="CaretBrush" Value="{DynamicResource Accent}"/>
      <Setter Property="FontSize" Value="14"/>
      <Setter Property="Padding" Value="9,7"/>
      <Setter Property="Template">
        <Setter.Value>
          <ControlTemplate TargetType="TextBox">
            <Border x:Name="bd" Background="{TemplateBinding Background}" BorderBrush="{DynamicResource CardBorder}" BorderThickness="1" CornerRadius="9" Padding="{TemplateBinding Padding}">
              <ScrollViewer x:Name="PART_ContentHost"/>
            </Border>
            <ControlTemplate.Triggers>
              <Trigger Property="IsKeyboardFocused" Value="True">
                <Setter TargetName="bd" Property="BorderBrush" Value="{DynamicResource Accent}"/>
              </Trigger>
            </ControlTemplate.Triggers>
          </ControlTemplate>
        </Setter.Value>
      </Setter>
    </Style>

    <Style x:Key="InputPass" TargetType="PasswordBox">
      <Setter Property="Background" Value="#FF1C140F"/>
      <Setter Property="Foreground" Value="#FFF5EDE4"/>
      <Setter Property="CaretBrush" Value="{DynamicResource Accent}"/>
      <Setter Property="FontSize" Value="14"/>
      <Setter Property="Padding" Value="9,7"/>
      <Setter Property="Template">
        <Setter.Value>
          <ControlTemplate TargetType="PasswordBox">
            <Border x:Name="bd" Background="{TemplateBinding Background}" BorderBrush="{DynamicResource CardBorder}" BorderThickness="1" CornerRadius="9" Padding="{TemplateBinding Padding}">
              <ScrollViewer x:Name="PART_ContentHost"/>
            </Border>
            <ControlTemplate.Triggers>
              <Trigger Property="IsKeyboardFocused" Value="True">
                <Setter TargetName="bd" Property="BorderBrush" Value="{DynamicResource Accent}"/>
              </Trigger>
            </ControlTemplate.Triggers>
          </ControlTemplate>
        </Setter.Value>
      </Setter>
    </Style>
  </Window.Resources>

  <Grid>
    <Border x:Name="Glow" Margin="22" CornerRadius="20" BorderThickness="2" BorderBrush="{DynamicResource AccentDim}" Background="Transparent">
      <Border.Effect>
        <DropShadowEffect x:Name="GlowFx" Color="#FFFF8A1E" BlurRadius="34" ShadowDepth="0" Opacity="0.55"/>
      </Border.Effect>
    </Border>

    <Border x:Name="Frame" Margin="22" CornerRadius="20" BorderThickness="1.5" BorderBrush="{DynamicResource Accent}" Background="#FF0A0705">
      <Grid x:Name="Root">
        <Grid x:Name="SpaceHost"/>

        <Grid>
          <Grid.ColumnDefinitions>
            <ColumnDefinition Width="380"/>
            <ColumnDefinition Width="*"/>
          </Grid.ColumnDefinitions>

          <!-- левая панель -->
          <Border Grid.Column="0" Background="#BF0C0806" BorderBrush="#26FFFFFF" BorderThickness="0,0,1,0" CornerRadius="18,0,0,18">
            <Grid Margin="20,58,12,12">
              <Grid.RowDefinitions>
                <RowDefinition Height="Auto"/>
                <RowDefinition Height="*"/>
                <RowDefinition Height="Auto"/>
              </Grid.RowDefinitions>

              <StackPanel Grid.Row="0" Orientation="Horizontal" Margin="0,0,0,10">
                <Button x:Name="BtnBack" Style="{StaticResource IconBtn}" Content="&#x2190;" FontSize="18" Width="36" Height="36" Margin="0,0,8,0" Visibility="Collapsed"/>
                <StackPanel>
                  <TextBlock x:Name="TitleTxt" Text="Управление" FontSize="28" FontWeight="Bold"/>
                  <TextBlock x:Name="SubTxt" Text="Телефон, туннель, обновления" FontSize="12" Foreground="{DynamicResource TextDim}" Margin="1,2,0,0" TextWrapping="Wrap" MaxWidth="320"/>
                </StackPanel>
              </StackPanel>

              <Grid Grid.Row="1">
                <ScrollViewer x:Name="Scroll" VerticalScrollBarVisibility="Auto" HorizontalScrollBarVisibility="Disabled" Padding="0,0,10,0">
                  <ScrollViewer.Resources>
                    <Style TargetType="ScrollBar" BasedOn="{StaticResource ThinScroll}"/>
                  </ScrollViewer.Resources>
                  <StackPanel x:Name="ListHost"/>
                </ScrollViewer>

                <Border x:Name="Overlay" Visibility="Collapsed" Background="#EB0C0806" CornerRadius="14" Margin="0,0,10,0">
                  <StackPanel VerticalAlignment="Center" HorizontalAlignment="Center" Width="270">
                    <TextBlock x:Name="OvStatus" Text="" FontSize="14" FontWeight="SemiBold" TextWrapping="Wrap" TextAlignment="Center" Margin="0,0,0,16"/>
                    <Border x:Name="OvTrack" Height="6" Width="260" CornerRadius="3" Background="#33FFFFFF" ClipToBounds="True">
                      <Border x:Name="OvBar" Height="6" Width="260" CornerRadius="3" Background="{DynamicResource Accent}" HorizontalAlignment="Left"/>
                    </Border>
                    <Button x:Name="OvCancel" Style="{StaticResource PillBtn}" Content="Отмена" Margin="0,22,0,0" HorizontalAlignment="Center"/>
                  </StackPanel>
                </Border>
              </Grid>

              <TextBlock x:Name="HintTxt" Grid.Row="2" Text="U пуск · S без разблок. · Q качество · X стоп · T настройки" FontSize="10.5" Foreground="{DynamicResource TextDim}" Margin="2,10,0,0"/>
            </Grid>
          </Border>

          <!-- правая часть: чёрная дыра и статус -->
          <Grid Grid.Column="1">
            <Ellipse x:Name="HoleHit" Width="150" Height="150" Fill="Transparent" HorizontalAlignment="Left" VerticalAlignment="Top" Margin="195,140,0,0" Cursor="Hand"/>
            <StackPanel VerticalAlignment="Top" HorizontalAlignment="Center" Margin="0,338,0,0" Width="440">
              <TextBlock x:Name="RightTitle" Text="Не подключено" FontSize="30" FontWeight="Bold" TextAlignment="Center" Foreground="{DynamicResource TextDim}"/>
              <TextBlock x:Name="RightSub" Text="" FontSize="12.5" Foreground="{DynamicResource TextDim}" TextAlignment="Center" TextWrapping="Wrap" Margin="0,6,0,0"/>
              <TextBlock x:Name="RightLive" Text="" FontSize="13" FontWeight="SemiBold" TextAlignment="Center" Margin="0,10,0,0"/>
              <WrapPanel x:Name="Chips" HorizontalAlignment="Center" Margin="0,14,0,0"/>
            </StackPanel>
            <Border x:Name="Toast" Visibility="Collapsed" VerticalAlignment="Bottom" HorizontalAlignment="Center" Margin="0,0,0,26" Padding="16,9" CornerRadius="14" Background="#F0140F0B" BorderBrush="{DynamicResource AccentDim}" BorderThickness="1" MaxWidth="470">
              <TextBlock x:Name="ToastTxt" FontSize="12.5" TextWrapping="Wrap" TextAlignment="Center"/>
            </Border>
          </Grid>
        </Grid>

        <!-- верхняя строка: заголовок, перетаскивание, кнопки -->
        <Grid x:Name="HeaderBar" VerticalAlignment="Top" Height="48" Background="#01000000">
          <StackPanel Orientation="Horizontal" Margin="22,0,0,0" VerticalAlignment="Center" IsHitTestVisible="False">
            <Border Width="22" Height="22" CornerRadius="11" Background="{DynamicResource AccentSoft}" BorderBrush="{DynamicResource Accent}" BorderThickness="1.5" VerticalAlignment="Center">
              <Ellipse Width="6" Height="6" Fill="{DynamicResource Accent}"/>
            </Border>
            <TextBlock Text="S C R C P Y" FontSize="11" FontWeight="SemiBold" Foreground="#FFD8CCC0" Margin="12,0,0,0" VerticalAlignment="Center"/>
          </StackPanel>
          <StackPanel Orientation="Horizontal" HorizontalAlignment="Right" Margin="0,0,14,0" VerticalAlignment="Center">
            <Button x:Name="BtnGear" Style="{StaticResource IconBtn}" Content="&#x2699;" FontSize="16" ToolTip="Настройки"/>
            <Button x:Name="BtnMin" Style="{StaticResource IconBtn}" Content="&#x2013;" FontSize="16" ToolTip="Свернуть"/>
            <Button x:Name="BtnClose" Style="{StaticResource IconBtn}" Content="&#x2715;" FontSize="13" ToolTip="Закрыть окно (сессия продолжит работать)"/>
          </StackPanel>
        </Grid>
      </Grid>
    </Border>
  </Grid>
</Window>
'@

$win = [System.Windows.Markup.XamlReader]::Load((New-Object System.Xml.XmlNodeReader ([xml]$xaml)))
function Ctl { param([string]$Name) return $win.FindName($Name) }

$script:Frame = Ctl 'Frame'
$script:Root = Ctl 'Root'
$script:GlowFx = Ctl 'GlowFx'
$script:ListHost = Ctl 'ListHost'
$script:Scroll = Ctl 'Scroll'
$script:TitleTxt = Ctl 'TitleTxt'
$script:SubTxt = Ctl 'SubTxt'
$script:HintTxt = Ctl 'HintTxt'
$script:BtnBack = Ctl 'BtnBack'
$script:BtnGear = Ctl 'BtnGear'
$script:BtnMin = Ctl 'BtnMin'
$script:BtnClose = Ctl 'BtnClose'
$script:HeaderBar = Ctl 'HeaderBar'
$script:Overlay = Ctl 'Overlay'
$script:OvStatus = Ctl 'OvStatus'
$script:OvBar = Ctl 'OvBar'
$script:OvCancel = Ctl 'OvCancel'
$script:HoleHit = Ctl 'HoleHit'
$script:RightTitle = Ctl 'RightTitle'
$script:RightSub = Ctl 'RightSub'
$script:RightLive = Ctl 'RightLive'
$script:Chips = Ctl 'Chips'
$script:Toast = Ctl 'Toast'
$script:ToastTxt = Ctl 'ToastTxt'

# вид космоса: самый нижний слой окна
$script:View = New-Object ScrcpyUi.SpaceView
[void](($win.FindName('SpaceHost')).Children.Add($script:View))

# значок программы (из exe) для окна и трея
$script:AppIcon = $null
try {
    if ($Exe -and (Test-Path -LiteralPath $Exe)) { $script:AppIcon = [System.Drawing.Icon]::ExtractAssociatedIcon($Exe) }
} catch { $script:AppIcon = $null }
if (-not $script:AppIcon) { $script:AppIcon = [System.Drawing.SystemIcons]::Application }
try {
    $win.Icon = [System.Windows.Interop.Imaging]::CreateBitmapSourceFromHIcon(
        $script:AppIcon.Handle, [System.Windows.Int32Rect]::Empty,
        [System.Windows.Media.Imaging.BitmapSizeOptions]::FromEmptyOptions())
} catch { }

# ---------------------------------------------------------------- состояние окна

$script:St = $null
$script:LastRaw = ''
$script:RowsSig = ''
$script:PageKey = ''
$script:InputVals = @{}
$script:FocusFirst = $false
$script:ShowSeq = $null
$script:Fails = 0
$script:Exiting = $false
$script:HelloSent = $false
$script:HiddenTicks = 0
$script:AccentHex = '#FF8A1E'
$script:LocalEditAt = [DateTime]::MinValue
$script:SettingsInit = $false
$script:Pending = @{}
$script:ChipsSig = ''
$script:OvAnimOn = $false
$script:BrushCache = @{}
$script:Sliders = @{}
$script:SliderPending = @{}
$script:SliderEditAt = [DateTime]::MinValue
$script:SyncingSlider = $false
$script:PcPid = 0
$script:PcTries = 0
$script:PcDone = $false
$script:Cur = @{ starCount = 260; holeColor = '#FF8A1E'; uiColor = '#FF8A1E'; brightness = 100; station = $true; planet = $true; shooting = $true }

$script:ToneColors = @{ 1 = '#FF3CDC82'; 2 = '#FFFFC846'; 3 = '#FFFF5A5A' }
$script:Palette = @('#FF8A1E', '#FFB000', '#FF4D3D', '#FF3FA4', '#B05CFF', '#4C8DFF', '#22D3EE', '#2EE6A6', '#7CE04A', '#F2F2F2')

function Write-UiLog {
    param([string]$Msg)
    try { Add-Content -LiteralPath (Join-Path $env:TEMP 'scrcpy-fork-ui.log') -Value ("{0:u} {1}" -f (Get-Date), $Msg) } catch { }
}

# ---------------------------------------------------------------- вспомогательные функции

function Get-Color {
    param([string]$Hex)
    return [System.Windows.Media.Color][System.Windows.Media.ColorConverter]::ConvertFromString($Hex)
}

function Br {
    param([string]$Hex)
    if (-not $script:BrushCache.ContainsKey($Hex)) {
        $b = [System.Windows.Media.SolidColorBrush]::new((Get-Color $Hex))
        $b.Freeze()
        $script:BrushCache[$Hex] = $b
    }
    return $script:BrushCache[$Hex]
}

function Set-Res {
    param($El, $Prop, [string]$Key)
    $El.SetResourceReference($Prop, $Key)
}

function Set-Accent {
    param([string]$Hex)
    $c = Get-Color $Hex
    $res = $win.Resources
    $res['Accent'] = [System.Windows.Media.SolidColorBrush]::new($c)
    $res['AccentSoft'] = [System.Windows.Media.SolidColorBrush]::new([System.Windows.Media.Color]::FromArgb(0x33, $c.R, $c.G, $c.B))
    $res['AccentDim'] = [System.Windows.Media.SolidColorBrush]::new([System.Windows.Media.Color]::FromArgb(0x80, $c.R, $c.G, $c.B))
    $lum = (0.299 * $c.R + 0.587 * $c.G + 0.114 * $c.B) / 255.0
    if ($lum -gt 0.5) { $on = '#FF1A0E04' } else { $on = '#FFFFF8F0' }
    $res['OnAccent'] = [System.Windows.Media.SolidColorBrush]::new((Get-Color $on))
    $script:GlowFx.Color = $c
    $script:AccentHex = $Hex
}

function New-Text {
    param([string]$Text, [double]$Size = 13, [string]$Weight = 'Normal', [string]$Dim = '')
    $t = New-Object System.Windows.Controls.TextBlock
    $t.Text = $Text
    $t.FontSize = $Size
    $t.FontWeight = [System.Windows.FontWeights]::$Weight
    $t.TextWrapping = 'Wrap'
    if ($Dim -eq 'dim') { $t.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'TextDim') }
    return $t
}

function New-CardBorder {
    $b = New-Object System.Windows.Controls.Border
    $b.CornerRadius = New-Object System.Windows.CornerRadius 13
    $b.BorderThickness = New-Object System.Windows.Thickness 1
    $b.Padding = New-Object System.Windows.Thickness 12, 10, 12, 10
    $b.Margin = New-Object System.Windows.Thickness 0, 0, 0, 8
    $b.SetResourceReference([System.Windows.Controls.Border]::BackgroundProperty, 'Card')
    $b.SetResourceReference([System.Windows.Controls.Border]::BorderBrushProperty, 'CardBorder')
    return $b
}

function Add-Hover {
    param($Card)
    $Card.Add_MouseEnter({ $args[0].SetResourceReference([System.Windows.Controls.Border]::BorderBrushProperty, 'AccentDim') })
    $Card.Add_MouseLeave({ $args[0].SetResourceReference([System.Windows.Controls.Border]::BorderBrushProperty, 'CardBorder') })
}

function New-IconBox {
    param([string]$Glyph)
    $box = New-Object System.Windows.Controls.Border
    $box.Width = 36
    $box.Height = 36
    $box.CornerRadius = New-Object System.Windows.CornerRadius 11
    $box.VerticalAlignment = 'Center'
    $box.Margin = New-Object System.Windows.Thickness 0, 0, 12, 0
    $box.SetResourceReference([System.Windows.Controls.Border]::BackgroundProperty, 'AccentSoft')
    $t = New-Text $Glyph 15 'Bold'
    $t.FontFamily = New-Object System.Windows.Media.FontFamily 'Segoe UI Symbol'
    $t.HorizontalAlignment = 'Center'
    $t.VerticalAlignment = 'Center'
    $t.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'Accent')
    $box.Child = $t
    return $box
}

function New-Switch {
    param([bool]$On)
    $track = New-Object System.Windows.Controls.Border
    $track.Width = 46
    $track.Height = 26
    $track.CornerRadius = New-Object System.Windows.CornerRadius 13
    $track.VerticalAlignment = 'Center'
    $knob = New-Object System.Windows.Shapes.Ellipse
    $knob.Width = 20
    $knob.Height = 20
    $knob.Fill = Br '#FFFFFFFF'
    $knob.VerticalAlignment = 'Center'
    if ($On) {
        $track.SetResourceReference([System.Windows.Controls.Border]::BackgroundProperty, 'Accent')
        $knob.HorizontalAlignment = 'Right'
        $knob.Margin = New-Object System.Windows.Thickness 0, 0, 3, 0
    } else {
        $track.Background = Br '#FF4A4038'
        $knob.HorizontalAlignment = 'Left'
        $knob.Margin = New-Object System.Windows.Thickness 3, 0, 0, 0
    }
    $track.Child = $knob
    return $track
}

function Send-Activate {
    param([int]$Row, [int]$Opt)
    $inputs = @{}
    foreach ($k in @($script:InputVals.Keys)) { $inputs[[string]$k] = [string]$script:InputVals[$k] }
    [void](Send-Cmd @{ cmd = 'activate'; row = $Row; opt = $Opt; inputs = $inputs })
}


# ---------------------------------------------------------------- графический ключ: рисование мышью

function Get-Gcd {
    param([int]$A, [int]$B)
    $A = [Math]::Abs($A)
    $B = [Math]::Abs($B)
    while ($B -ne 0) {
        $t = $B
        $B = $A % $B
        $A = $t
    }
    return $A
}

# добавляет ячейку в ключ вместе с точками, через которые проходит прямая (так делает и Android)
function Add-PatternCell {
    param($S, [int]$Cell)
    $n = [int]$S.N
    if ($S.Path.Contains($Cell)) { return }
    if ($S.Path.Count -gt 0) {
        $prev = [int]$S.Path[$S.Path.Count - 1]
        $r1 = [int][Math]::Floor(($prev - 1) / $n)
        $c1 = ($prev - 1) % $n
        $r2 = [int][Math]::Floor(($Cell - 1) / $n)
        $c2 = ($Cell - 1) % $n
        $dr = $r2 - $r1
        $dc = $c2 - $c1
        $g = Get-Gcd $dr $dc
        for ($k = 1; $k -lt $g; $k++) {
            $mid = [int](($r1 + ($dr / $g) * $k) * $n + $c1 + ($dc / $g) * $k + 1)
            if (-not $S.Path.Contains($mid)) { $S.Path.Add($mid) }
        }
    }
    $S.Path.Add($Cell)
}

# номер ячейки под курсором (0 - мимо)
function Get-PatternHit {
    param($S, [double]$X, [double]$Y)
    $n = [int]$S.N
    $limit = [Math]::Max(14.0, [double]$S.Step * 0.36)
    for ($r = 0; $r -lt $n; $r++) {
        for ($c = 0; $c -lt $n; $c++) {
            $cx = $S.Pad + $c * $S.Step
            $cy = $S.Pad + $r * $S.Step
            if ([Math]::Sqrt(($X - $cx) * ($X - $cx) + ($Y - $cy) * ($Y - $cy)) -le $limit) { return ($r * $n + $c + 1) }
        }
    }
    return 0
}

function Redraw-Pattern {
    param($S, $Cursor)
    $cv = $S.Canvas
    $cv.Children.Clear()
    $n = [int]$S.N
    $pts = New-Object System.Windows.Media.PointCollection
    foreach ($cell in $S.Path) {
        $r = [int][Math]::Floor(($cell - 1) / $n)
        $c = ($cell - 1) % $n
        $pts.Add((New-Object System.Windows.Point -ArgumentList ($S.Pad + $c * $S.Step), ($S.Pad + $r * $S.Step)))
    }
    if ($S.Active -and $Cursor -and $pts.Count -ge 1) { $pts.Add($Cursor) }
    if ($pts.Count -ge 2) {
        $pl = New-Object System.Windows.Shapes.Polyline
        $pl.Points = $pts
        $pl.StrokeThickness = 5
        $pl.StrokeLineJoin = 'Round'
        $pl.StrokeStartLineCap = 'Round'
        $pl.StrokeEndLineCap = 'Round'
        $pl.Opacity = 0.85
        $pl.SetResourceReference([System.Windows.Shapes.Shape]::StrokeProperty, 'Accent')
        [void]$cv.Children.Add($pl)
    }
    for ($r = 0; $r -lt $n; $r++) {
        for ($c = 0; $c -lt $n; $c++) {
            $cell = $r * $n + $c + 1
            $cx = $S.Pad + $c * $S.Step
            $cy = $S.Pad + $r * $S.Step
            $idx = $S.Path.IndexOf($cell)
            $e = New-Object System.Windows.Shapes.Ellipse
            if ($idx -ge 0) {
                $e.Width = 26
                $e.Height = 26
                $e.SetResourceReference([System.Windows.Shapes.Shape]::FillProperty, 'Accent')
            } else {
                $e.Width = 12
                $e.Height = 12
                $e.Fill = Br '#FF74665A'
            }
            [System.Windows.Controls.Canvas]::SetLeft($e, $cx - $e.Width / 2)
            [System.Windows.Controls.Canvas]::SetTop($e, $cy - $e.Height / 2)
            [void]$cv.Children.Add($e)
            if ($idx -ge 0) {
                $t = New-Text ([string]($idx + 1)) 11 'Bold'
                $t.TextWrapping = 'NoWrap'
                $t.Width = 26
                $t.TextAlignment = 'Center'
                $t.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'OnAccent')
                [System.Windows.Controls.Canvas]::SetLeft($t, $cx - 13)
                [System.Windows.Controls.Canvas]::SetTop($t, $cy - 8)
                [void]$cv.Children.Add($t)
            }
        }
    }
    $count = $S.Path.Count
    if ($count -eq 0) { $S.Info.Text = 'Ключ не нарисован' }
    elseif ($count -lt 4) { $S.Info.Text = "Точек: $count. Нужно минимум 4" }
    else { $S.Info.Text = "Точек: $count" }
}

function New-PatternRow {
    param($R, [int]$Index)
    $n = [Math]::Max(3, [Math]::Min(6, [int]$R.max))
    $card = New-CardBorder
    $outer = New-Object System.Windows.Controls.StackPanel

    $top = New-Object System.Windows.Controls.StackPanel
    $top.Orientation = 'Horizontal'
    [void]$top.Children.Add((New-IconBox ([string]$R.icon)))
    $head = New-Object System.Windows.Controls.StackPanel
    $head.VerticalAlignment = 'Center'
    $head.MaxWidth = 250
    [void]$head.Children.Add((New-Text ([string]$R.title) 13.5 'SemiBold'))
    $sub = New-Text ([string]$R.sub) 11.5 'Normal' 'dim'
    $sub.Margin = New-Object System.Windows.Thickness 0, 2, 0, 0
    [void]$head.Children.Add($sub)
    [void]$top.Children.Add($head)
    [void]$outer.Children.Add($top)

    $size = 270.0
    $pad = 24.0
    $cv = New-Object System.Windows.Controls.Canvas
    $cv.Width = $size
    $cv.Height = $size
    $cv.Background = Br '#01000000'
    $cv.HorizontalAlignment = 'Center'
    $cv.Margin = New-Object System.Windows.Thickness 0, 12, 0, 4
    $cv.Cursor = [System.Windows.Input.Cursors]::Hand
    $info = New-Text '' 12 'Normal' 'dim'
    $info.TextAlignment = 'Center'
    $info.HorizontalAlignment = 'Center'

    $state = @{
        N      = $n
        Index  = $Index
        Pad    = $pad
        Step   = ($size - 2 * $pad) / ($n - 1)
        Path   = (New-Object 'System.Collections.Generic.List[int]')
        Active = $false
        Canvas = $cv
        Info   = $info
    }
    # сохранённый ключ (ответ движка)
    foreach ($m in [regex]::Matches([string]$R.text, '\d+')) {
        $v = [int]$m.Value
        if ($v -ge 1 -and $v -le ($n * $n)) { Add-PatternCell $state $v }
    }
    $cv.Tag = $state

    $cv.Add_MouseLeftButtonDown({
        $s = $args[0].Tag
        $p = $args[1].GetPosition($args[0])
        $cell = Get-PatternHit $s $p.X $p.Y
        if ($cell -gt 0) {
            $s.Path.Clear()
            Add-PatternCell $s $cell
            $s.Active = $true
            [void]$args[0].CaptureMouse()
            Redraw-Pattern $s $p
        }
    })
    $cv.Add_MouseMove({
        $s = $args[0].Tag
        if (-not $s.Active) { return }
        $p = $args[1].GetPosition($args[0])
        $cell = Get-PatternHit $s $p.X $p.Y
        if ($cell -gt 0 -and -not $s.Path.Contains($cell)) { Add-PatternCell $s $cell }
        Redraw-Pattern $s $p
    })
    $cv.Add_MouseLeftButtonUp({
        $s = $args[0].Tag
        if (-not $s.Active) { return }
        $s.Active = $false
        $args[0].ReleaseMouseCapture()
        Redraw-Pattern $s $null
        $script:InputVals[[string]$s.Index] = ($s.Path -join '-')
        Send-Activate ([int]$s.Index) -1
    })

    Redraw-Pattern $state $null
    [void]$outer.Children.Add($cv)
    [void]$outer.Children.Add($info)
    $card.Child = $outer
    return $card
}

# ---------------------------------------------------------------- строки списка (страницы движка)

function Apply-PcVolume {
    param([int]$Pct)
    if (-not $script:AudioOk -or -not $script:St) { return }
    $procId = [int]$script:St.scrcpyPid
    if ($procId -gt 0) {
        try { [void][ScrcpyUi.AudioCtl]::SetVolume($procId, [single]($Pct / 100.0)) } catch { }
    }
}

# ползунок 0..100 (громкость телефона, громкость звука на ПК)
function New-SliderRow {
    param($R, [int]$Index)
    $card = New-CardBorder
    $outer = New-Object System.Windows.Controls.StackPanel

    $top = New-Object System.Windows.Controls.Grid
    foreach ($w in @('Auto', '*', 'Auto')) {
        $cd = New-Object System.Windows.Controls.ColumnDefinition
        $cd.Width = [System.Windows.GridLength]::Auto
        if ($w -eq '*') { $cd.Width = New-Object System.Windows.GridLength 1, ([System.Windows.GridUnitType]::Star) }
        [void]$top.ColumnDefinitions.Add($cd)
    }
    $icon = New-IconBox ([string]$R.icon)
    [System.Windows.Controls.Grid]::SetColumn($icon, 0)
    [void]$top.Children.Add($icon)

    $stack = New-Object System.Windows.Controls.StackPanel
    $stack.VerticalAlignment = 'Center'
    [void]$stack.Children.Add((New-Text ([string]$R.title) 13.5 'SemiBold'))
    $sub = New-Text ([string]$R.sub) 11.5 'Normal' 'dim'
    $sub.Margin = New-Object System.Windows.Thickness 0, 2, 0, 0
    $tone = [int]$R.tone
    if ($tone -ge 1 -and $tone -le 3) { $sub.Foreground = Br $script:ToneColors[$tone] }
    [void]$stack.Children.Add($sub)
    [System.Windows.Controls.Grid]::SetColumn($stack, 1)
    [void]$top.Children.Add($stack)

    $label = New-Text ("{0} %" -f [int]$R.val) 13 'Bold'
    $label.TextWrapping = 'NoWrap'
    $label.VerticalAlignment = 'Center'
    $label.Margin = New-Object System.Windows.Thickness 10, 0, 0, 0
    $label.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'Accent')
    [System.Windows.Controls.Grid]::SetColumn($label, 2)
    [void]$top.Children.Add($label)
    [void]$outer.Children.Add($top)

    $sl = New-Object System.Windows.Controls.Slider
    $sl.Style = $win.Resources['OrangeSlider']
    $sl.Minimum = 0
    $sl.Maximum = 100
    $sl.SmallChange = 1
    $sl.LargeChange = 10
    $sl.Value = [double][Math]::Max(0, [Math]::Min(100, [int]$R.val))
    $sl.Margin = New-Object System.Windows.Thickness 48, 8, 0, 0
    $sl.Tag = @{ Row = $Index; Key = [string]$R.key; Label = $label }
    $sl.Add_ValueChanged({
        if ($script:SyncingSlider) { return }
        $t = $args[0].Tag
        $v = [int][Math]::Round($args[0].Value)
        $t.Label.Text = "$v %"
        $script:SliderPending[[string]$t.Row] = $v
        $script:SliderEditAt = [DateTime]::UtcNow
        if ($t.Key -eq 'pcVolume') { Apply-PcVolume $v }
        $script:SliderTimer.Stop()
        $script:SliderTimer.Start()
    })
    $script:Sliders[[string]$R.key] = $sl
    [void]$outer.Children.Add($sl)
    $card.Child = $outer
    return $card
}

function Flush-Sliders {
    $script:SliderTimer.Stop()
    $items = @($script:SliderPending.GetEnumerator())
    $script:SliderPending = @{}
    foreach ($kv in $items) {
        [void](Send-Cmd @{ cmd = 'activate'; row = [int]$kv.Key; opt = [int]$kv.Value; inputs = @{} })
    }
}

function New-RowElement {
    param($R, [int]$Index)
    $kind = [int]$R.kind

    if ($kind -eq 0) {
        $h = New-Text ([string]$R.title) 11 'Bold' 'dim'
        $h.Margin = New-Object System.Windows.Thickness 4, 10, 0, 6
        return $h
    }

    if ($kind -eq 9) { return (New-SliderRow $R $Index) }
    if ($kind -eq 10) { return (New-PatternRow $R $Index) }

    $card = New-CardBorder
    $grid = New-Object System.Windows.Controls.Grid
    foreach ($w in @('Auto', '*', 'Auto')) {
        $cd = New-Object System.Windows.Controls.ColumnDefinition
        $cd.Width = [System.Windows.GridLength]::Auto
        if ($w -eq '*') { $cd.Width = New-Object System.Windows.GridLength 1, ([System.Windows.GridUnitType]::Star) }
        [void]$grid.ColumnDefinitions.Add($cd)
    }
    $icon = New-IconBox ([string]$R.icon)
    [System.Windows.Controls.Grid]::SetColumn($icon, 0)
    [void]$grid.Children.Add($icon)

    $stack = New-Object System.Windows.Controls.StackPanel
    $stack.VerticalAlignment = 'Center'
    $title = New-Text ([string]$R.title) 13.5 'SemiBold'
    [void]$stack.Children.Add($title)
    $subText = [string]$R.sub
    if ($subText -and $kind -ne 8) {
        $sub = New-Text $subText 11.5 'Normal' 'dim'
        $sub.Margin = New-Object System.Windows.Thickness 0, 2, 0, 0
        $tone = [int]$R.tone
        if ($tone -ge 1 -and $tone -le 3) { $sub.Foreground = Br $script:ToneColors[$tone] }
        [void]$stack.Children.Add($sub)
    }
    [System.Windows.Controls.Grid]::SetColumn($stack, 1)
    [void]$grid.Children.Add($stack)

    $ctl = $null
    switch ($kind) {
        1 { # переключатель
            $ctl = New-Switch ([int]$R.val -eq 1)
        }
        2 { # выбор из вариантов
            $seg = New-Object System.Windows.Controls.Border
            $seg.CornerRadius = New-Object System.Windows.CornerRadius 9
            $seg.Background = Br '#FF241B15'
            $seg.Padding = New-Object System.Windows.Thickness 2
            $seg.VerticalAlignment = 'Center'
            $sp = New-Object System.Windows.Controls.StackPanel
            $sp.Orientation = 'Horizontal'
            $oi = 0
            foreach ($o in @($R.opts)) {
                $pill = New-Object System.Windows.Controls.Border
                $pill.CornerRadius = New-Object System.Windows.CornerRadius 7
                $pill.Padding = New-Object System.Windows.Thickness 10, 4, 10, 4
                $pill.Cursor = [System.Windows.Input.Cursors]::Hand
                $pill.Tag = "$Index|$oi"
                $pt = New-Text ([string]$o) 12 'SemiBold'
                $pt.TextWrapping = 'NoWrap'
                if ($oi -eq [int]$R.val) {
                    $pill.SetResourceReference([System.Windows.Controls.Border]::BackgroundProperty, 'Accent')
                    $pt.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'OnAccent')
                } else {
                    $pt.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'TextDim')
                }
                $pill.Child = $pt
                $pill.Add_MouseLeftButtonUp({
                    $parts = ([string]$args[0].Tag).Split('|')
                    Send-Activate ([int]$parts[0]) ([int]$parts[1])
                    $args[1].Handled = $true
                })
                [void]$sp.Children.Add($pill)
                $oi++
            }
            $seg.Child = $sp
            $totalLen = 0
            foreach ($o in @($R.opts)) { $totalLen += ([string]$o).Length }
            if ($totalLen -gt 14) {
                # длинные варианты не помещаются справа от названия: ставим их под названием
                $seg.HorizontalAlignment = 'Left'
                $seg.Margin = New-Object System.Windows.Thickness 0, 8, 0, 0
                [void]$stack.Children.Add($seg)
            } else {
                $ctl = $seg
            }
        }
        3 { # цвета (в окне WPF оформление настраивается на своей вкладке)
            $ctl = New-Text ([string]@($R.opts)[[int]$R.val]) 12 'SemiBold'
            $ctl.VerticalAlignment = 'Center'
            $ctl.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'Accent')
        }
        4 { # список с листанием
            $opts = @($R.opts)
            $idx = [Math]::Max(0, [Math]::Min([int]$R.val, $opts.Count - 1))
            $ctl = New-Text ([string]$opts[$idx] + ' ' + [char]0x25BE) 13 'Bold'
            $ctl.TextWrapping = 'NoWrap'
            $ctl.VerticalAlignment = 'Center'
            $ctl.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'Accent')
        }
        5 { # кнопка
            $btn = New-Object System.Windows.Controls.Button
            $btn.Style = $win.Resources['PillBtn']
            $btn.Content = [string]$R.btn
            $btn.VerticalAlignment = 'Center'
            $btn.Tag = $Index
            $btn.Add_Click({ Send-Activate ([int]$args[0].Tag) -1 })
            $ctl = $btn
        }
        6 { # переход на другую страницу
            $ctl = New-Text ([string][char]0x203A) 22 'Normal' 'dim'
            $ctl.VerticalAlignment = 'Center'
        }
        8 { # поле ввода
            $stack.Children.Clear()
            [void]$stack.Children.Add($title)
            if ($R.sub) {
                $hint = New-Text ([string]$R.sub) 11.5 'Normal' 'dim'
                $hint.Margin = New-Object System.Windows.Thickness 0, 2, 0, 0
                [void]$stack.Children.Add($hint)
            }
            $box = $null
            if ($R.mask) {
                $box = New-Object System.Windows.Controls.PasswordBox
                $box.Style = $win.Resources['InputPass']
                $box.Password = [string]$script:InputVals[[string]$Index]
                $box.Tag = $Index
                if ([int]$R.max -gt 0) { $box.MaxLength = [int]$R.max }
                $box.Add_PasswordChanged({ $script:InputVals[[string]$args[0].Tag] = $args[0].Password })
            } else {
                $box = New-Object System.Windows.Controls.TextBox
                $box.Style = $win.Resources['InputText']
                $box.Text = [string]$script:InputVals[[string]$Index]
                $box.Tag = $Index
                if ([int]$R.max -gt 0) { $box.MaxLength = [int]$R.max }
                $box.Add_TextChanged({ $script:InputVals[[string]$args[0].Tag] = $args[0].Text })
            }
            $box.Margin = New-Object System.Windows.Thickness 0, 8, 0, 0
            $box.Add_KeyDown({
                if ($args[1].Key -eq 'Return') {
                    $args[1].Handled = $true
                    Send-Activate ([int]$args[0].Tag) -1
                }
            })
            if ($R.hint) { $box.ToolTip = [string]$R.hint }
            [void]$stack.Children.Add($box)
            if (-not $script:FirstInput) { $script:FirstInput = $box }
        }
    }
    if ($ctl) {
        $ctl.Margin = New-Object System.Windows.Thickness 10, 0, 0, 0
        $ctl.VerticalAlignment = 'Center'
        [System.Windows.Controls.Grid]::SetColumn($ctl, 2)
        [void]$grid.Children.Add($ctl)
    }
    $card.Child = $grid

    if ($kind -eq 1 -or $kind -eq 4 -or $kind -eq 6) {
        $card.Cursor = [System.Windows.Input.Cursors]::Hand
        $card.Tag = $Index
        $card.Add_MouseLeftButtonUp({ Send-Activate ([int]$args[0].Tag) -2 })
        Add-Hover $card
    }
    return $card
}

function New-TabBar {
    param([int]$Tab)
    $outer = New-Object System.Windows.Controls.Border
    $outer.CornerRadius = New-Object System.Windows.CornerRadius 12
    $outer.Background = Br '#FF1E1611'
    $outer.Padding = New-Object System.Windows.Thickness 3
    $outer.Margin = New-Object System.Windows.Thickness 0, 0, 0, 12
    $ug = New-Object System.Windows.Controls.Primitives.UniformGrid
    $ug.Columns = 3
    $names = @('Основные', 'Оформление', 'О приложении')
    for ($i = 0; $i -lt 3; $i++) {
        $b = New-Object System.Windows.Controls.Border
        $b.CornerRadius = New-Object System.Windows.CornerRadius 9
        $b.Padding = New-Object System.Windows.Thickness 4, 7, 4, 7
        $b.Cursor = [System.Windows.Input.Cursors]::Hand
        $b.Tag = $i
        $t = New-Text $names[$i] 12 'SemiBold'
        $t.TextWrapping = 'NoWrap'
        $t.TextAlignment = 'Center'
        if ($i -eq $Tab) {
            $b.SetResourceReference([System.Windows.Controls.Border]::BackgroundProperty, 'Accent')
            $t.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'OnAccent')
        } else {
            $t.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'TextDim')
        }
        $b.Child = $t
        $b.Add_MouseLeftButtonUp({ [void](Send-Cmd @{ cmd = 'tab'; tab = [int]$args[0].Tag }) })
        [void]$ug.Children.Add($b)
    }
    $outer.Child = $ug
    return $outer
}

# ---------------------------------------------------------------- оформление (своя вкладка)

function Flush-Sets {
    $script:FlushTimer.Stop()
    $items = @($script:Pending.GetEnumerator())
    $script:Pending = @{}
    foreach ($kv in $items) {
        if ($kv.Value -is [string]) {
            [void](Send-Cmd @{ cmd = 'set'; name = [string]$kv.Key; str = [string]$kv.Value })
        } else {
            [void](Send-Cmd @{ cmd = 'set'; name = [string]$kv.Key; num = [int]$kv.Value })
        }
    }
}

function Apply-Appearance {
    $c = $script:Cur
    $v = $script:View
    $v.StarCount = [int]$c.starCount
    $v.HoleColor = Get-Color ([string]$c.holeColor)
    $v.Brightness = [double]$c.brightness / 100.0
    $v.ShowStation = [bool]$c.station
    $v.ShowPlanet = [bool]$c.planet
    $v.ShowShooting = [bool]$c.shooting
    if ([string]$c.uiColor -ne $script:AccentHex) {
        Set-Accent ([string]$c.uiColor)
        $script:RowsSig = ''
    }
}

function Set-Appearance {
    param([string]$Name, $Value)
    switch ($Name) {
        'starCount' { $script:Cur.starCount = [int]$Value }
        'brightness' { $script:Cur.brightness = [int]$Value }
        'holeColor' { $script:Cur.holeColor = [string]$Value }
        'uiColor' { $script:Cur.uiColor = [string]$Value }
        'station' { $script:Cur.station = [bool]([int]$Value) }
        'planet' { $script:Cur.planet = [bool]([int]$Value) }
        'shooting' { $script:Cur.shooting = [bool]([int]$Value) }
    }
    Apply-Appearance
    $script:LocalEditAt = [DateTime]::UtcNow
    $script:Pending[$Name] = $Value
    $script:FlushTimer.Stop()
    $script:FlushTimer.Start()
}

function Refresh-Appearance {
    $off = $script:Scroll.VerticalOffset
    $script:ListHost.Children.Clear()
    [void]$script:ListHost.Children.Add((New-TabBar 1))
    Build-Appearance
    $script:Scroll.UpdateLayout()
    $script:Scroll.ScrollToVerticalOffset($off)
}

function New-SectionCard {
    param([string]$Title, [string]$Sub)
    $card = New-CardBorder
    $body = New-Object System.Windows.Controls.StackPanel
    [void]$body.Children.Add((New-Text $Title 13.5 'SemiBold'))
    if ($Sub) {
        $s = New-Text $Sub 11.5 'Normal' 'dim'
        $s.Margin = New-Object System.Windows.Thickness 0, 2, 0, 0
        [void]$body.Children.Add($s)
    }
    $card.Child = $body
    return @{ Card = $card; Body = $body }
}

function New-SliderCard {
    param([string]$Name, [string]$Title, [string]$Sub, [double]$Min, [double]$Max, [double]$Val, [string]$Suffix)
    $sc = New-SectionCard $Title $Sub
    $label = New-Text ("{0}{1}" -f [int]$Val, $Suffix) 13 'Bold'
    $label.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'Accent')
    $label.HorizontalAlignment = 'Right'
    $label.Margin = New-Object System.Windows.Thickness 0, -34, 0, 0
    [void]$sc.Body.Children.Add($label)
    $sl = New-Object System.Windows.Controls.Slider
    $sl.Style = $win.Resources['OrangeSlider']
    $sl.Minimum = $Min
    $sl.Maximum = $Max
    $sl.Value = $Val
    $sl.Margin = New-Object System.Windows.Thickness 0, 12, 0, 0
    $sl.Tag = @{ Name = $Name; Label = $label; Suffix = $Suffix }
    $sl.Add_ValueChanged({
        $t = $args[0].Tag
        $v = [int][Math]::Round($args[0].Value)
        $t.Label.Text = "$v$($t.Suffix)"
        Set-Appearance $t.Name $v
    })
    [void]$sc.Body.Children.Add($sl)
    return $sc.Card
}

function New-ToggleCard {
    param([string]$Name, [string]$Title, [string]$Sub, [bool]$On)
    $card = New-CardBorder
    $g = New-Object System.Windows.Controls.Grid
    $c0 = New-Object System.Windows.Controls.ColumnDefinition
    $c0.Width = New-Object System.Windows.GridLength 1, ([System.Windows.GridUnitType]::Star)
    $c1 = New-Object System.Windows.Controls.ColumnDefinition
    $c1.Width = [System.Windows.GridLength]::Auto
    [void]$g.ColumnDefinitions.Add($c0)
    [void]$g.ColumnDefinitions.Add($c1)
    $st = New-Object System.Windows.Controls.StackPanel
    $st.VerticalAlignment = 'Center'
    [void]$st.Children.Add((New-Text $Title 13.5 'SemiBold'))
    if ($Sub) {
        $s = New-Text $Sub 11.5 'Normal' 'dim'
        $s.Margin = New-Object System.Windows.Thickness 0, 2, 0, 0
        [void]$st.Children.Add($s)
    }
    [void]$g.Children.Add($st)
    $sw = New-Switch $On
    [System.Windows.Controls.Grid]::SetColumn($sw, 1)
    [void]$g.Children.Add($sw)
    $card.Child = $g
    $card.Tag = @{ Name = $Name; On = $On }
    $card.Cursor = [System.Windows.Input.Cursors]::Hand
    $card.Add_MouseLeftButtonUp({
        $t = $args[0].Tag
        if ($t.On) { $nv = 0 } else { $nv = 1 }
        Set-Appearance $t.Name $nv
        Refresh-Appearance
    })
    Add-Hover $card
    return $card
}

function Test-Hex {
    param([string]$Text)
    return ($Text -match '^#?[0-9A-Fa-f]{6}$')
}

function New-ColorCard {
    param([string]$Name, [string]$Title, [string]$Sub, [string]$Hex)
    $sc = New-SectionCard $Title $Sub
    $wrap = New-Object System.Windows.Controls.WrapPanel
    $wrap.Margin = New-Object System.Windows.Thickness 0, 12, 0, 0
    foreach ($p in $script:Palette) {
        $e = New-Object System.Windows.Shapes.Ellipse
        $e.Width = 26
        $e.Height = 26
        $e.Margin = New-Object System.Windows.Thickness 0, 0, 9, 9
        $e.Fill = Br ('#FF' + $p.Substring(1))
        $e.StrokeThickness = 2.5
        if ($p -ieq $Hex) { $e.Stroke = Br '#FFFFFFFF' } else { $e.Stroke = Br '#00000000' }
        $e.Cursor = [System.Windows.Input.Cursors]::Hand
        $e.Tag = @{ Name = $Name; Hex = $p }
        $e.Add_MouseLeftButtonUp({
            $t = $args[0].Tag
            Set-Appearance $t.Name $t.Hex
            Refresh-Appearance
        })
        [void]$wrap.Children.Add($e)
    }
    [void]$sc.Body.Children.Add($wrap)

    $row = New-Object System.Windows.Controls.StackPanel
    $row.Orientation = 'Horizontal'
    $tb = New-Object System.Windows.Controls.TextBox
    $tb.Style = $win.Resources['InputText']
    $tb.Width = 110
    $tb.MaxLength = 7
    $tb.Text = $Hex
    $tb.Tag = $Name
    $apply = {
        param($box)
        $txt = $box.Text.Trim()
        if (Test-Hex $txt) {
            if (-not $txt.StartsWith('#')) { $txt = '#' + $txt }
            Set-Appearance ([string]$box.Tag) $txt.ToUpper()
            Refresh-Appearance
        }
    }
    $tb.Add_KeyDown({
        if ($args[1].Key -eq 'Return') {
            $args[1].Handled = $true
            $txt = $args[0].Text.Trim()
            if (Test-Hex $txt) {
                if (-not $txt.StartsWith('#')) { $txt = '#' + $txt }
                Set-Appearance ([string]$args[0].Tag) $txt.ToUpper()
                Refresh-Appearance
            }
        }
    })
    [void]$row.Children.Add($tb)
    $pick = New-Object System.Windows.Controls.Button
    $pick.Style = $win.Resources['PillBtn']
    $pick.Content = 'Выбрать цвет…'
    $pick.Margin = New-Object System.Windows.Thickness 10, 0, 0, 0
    $pick.Tag = @{ Name = $Name; Hex = $Hex }
    $pick.Add_Click({
        $t = $args[0].Tag
        $dlg = New-Object System.Windows.Forms.ColorDialog
        $dlg.FullOpen = $true
        $cur = Get-Color $t.Hex
        $dlg.Color = [System.Drawing.Color]::FromArgb($cur.R, $cur.G, $cur.B)
        if ($dlg.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) {
            $hx = '#{0:X2}{1:X2}{2:X2}' -f $dlg.Color.R, $dlg.Color.G, $dlg.Color.B
            Set-Appearance $t.Name $hx
            Refresh-Appearance
        }
    })
    [void]$row.Children.Add($pick)
    [void]$sc.Body.Children.Add($row)
    return $sc.Card
}

function Build-Appearance {
    $c = $script:Cur
    $h = New-Text 'ЦВЕТА' 11 'Bold' 'dim'
    $h.Margin = New-Object System.Windows.Thickness 4, 4, 0, 6
    [void]$script:ListHost.Children.Add($h)
    [void]$script:ListHost.Children.Add((New-ColorCard 'holeColor' 'Цвет чёрной дыры' 'Диск, свечение, планета и станция' ([string]$c.holeColor)))
    [void]$script:ListHost.Children.Add((New-ColorCard 'uiColor' 'Цвет приложения' 'Рамка, кнопки, переключатели' ([string]$c.uiColor)))
    $h2 = New-Text 'КОСМОС' 11 'Bold' 'dim'
    $h2.Margin = New-Object System.Windows.Thickness 4, 8, 0, 6
    [void]$script:ListHost.Children.Add($h2)
    [void]$script:ListHost.Children.Add((New-SliderCard 'starCount' 'Количество звёзд' 'От пустого неба до плотного звездопада' 0 800 ([double]$c.starCount) ''))
    [void]$script:ListHost.Children.Add((New-SliderCard 'brightness' 'Яркость' 'Звёзды, свечение и диск дыры' 30 150 ([double]$c.brightness) ' %'))
    [void]$script:ListHost.Children.Add((New-ToggleCard 'station' 'Космическая станция' 'Медленно дрейфует в углу' ([bool]$c.station)))
    [void]$script:ListHost.Children.Add((New-ToggleCard 'planet' 'Планета на орбите' 'Летает вокруг чёрной дыры' ([bool]$c.planet)))
    [void]$script:ListHost.Children.Add((New-ToggleCard 'shooting' 'Падающие звёзды' 'Изредка, по диагонали' ([bool]$c.shooting)))
    $reset = New-Object System.Windows.Controls.Button
    $reset.Style = $win.Resources['PillBtn']
    $reset.Content = 'Сбросить оформление'
    $reset.HorizontalAlignment = 'Left'
    $reset.Margin = New-Object System.Windows.Thickness 0, 6, 0, 14
    $reset.Add_Click({
        $script:Pending = @{}
        [void](Send-Cmd @{ cmd = 'set'; name = 'resetStyle' })
        $script:LocalEditAt = [DateTime]::MinValue
    })
    [void]$script:ListHost.Children.Add($reset)
}

# ---------------------------------------------------------------- применение состояния движка

function Layout-View {
    $w = $script:Root.ActualWidth
    if ($w -lt 400) { $w = 916 }
    $script:View.HoleX = 380 + ($w - 380) / 2
    $script:View.HoleY = 215
    $script:View.StationX = $w - 92
    $script:View.StationY = 92
}

function Show-Window {
    $win.Show()
    if ($win.WindowState -eq [System.Windows.WindowState]::Minimized) { $win.WindowState = [System.Windows.WindowState]::Normal }
    [void]$win.Activate()
    $script:HiddenTicks = 0
}

function Exit-App {
    param([bool]$SendQuit)
    if ($script:Exiting) { return }
    $script:Exiting = $true
    if ($SendQuit) { [void](Send-Cmd @{ cmd = 'quit' }) }
    try { $script:Timer.Stop() } catch { }
    try { $script:FlushTimer.Stop() } catch { }
    try { $script:SliderTimer.Stop() } catch { }
    try { $script:Tray.Visible = $false; $script:Tray.Dispose() } catch { }
    try { $script:App.Shutdown() } catch { }
}

function Sync-Settings {
    param($S)
    $stale = (([DateTime]::UtcNow - $script:LocalEditAt).TotalSeconds -gt 2.0)
    if ($script:SettingsInit -and -not $stale) { return }
    $c = $script:Cur
    $changed = (-not $script:SettingsInit)
    if ([int]$c.starCount -ne [int]$S.starCount) { $c.starCount = [int]$S.starCount; $changed = $true }
    if ([int]$c.brightness -ne [int]$S.brightness) { $c.brightness = [int]$S.brightness; $changed = $true }
    if ([string]$c.holeColor -ne [string]$S.holeColor) { $c.holeColor = [string]$S.holeColor; $changed = $true }
    if ([string]$c.uiColor -ne [string]$S.uiColor) { $c.uiColor = [string]$S.uiColor; $changed = $true }
    if ([bool]$c.station -ne [bool]$S.station) { $c.station = [bool]$S.station; $changed = $true }
    if ([bool]$c.planet -ne [bool]$S.planet) { $c.planet = [bool]$S.planet; $changed = $true }
    if ([bool]$c.shooting -ne [bool]$S.shooting) { $c.shooting = [bool]$S.shooting; $changed = $true }
    $script:SettingsInit = $true
    if ($changed) {
        Apply-Appearance
        if ($script:St -and [string]$script:St.page -eq 'settings' -and [int]$script:St.tab -eq 1) { Refresh-Appearance }
    }
}

function Get-RowsSig {
    param($St)
    $sb = New-Object System.Text.StringBuilder
    [void]$sb.Append("$($St.page)|$($St.tab)|$($St.title)|$($St.variant)|$($script:AccentHex)|")
    if ([string]$St.page -eq 'settings' -and [int]$St.tab -eq 1) { return $sb.ToString() }
    foreach ($l in @($St.lines)) { [void]$sb.Append("L:$l;") }
    foreach ($r in @($St.rows)) {
        $v = $r.val
        if ([int]$r.kind -eq 9) { $v = '' }   # положение ползунка обновляется на месте, без перестройки списка
        if ([int]$r.kind -eq 10) { $v = $r.text }   # нарисованный ключ: после ответа движка рисуем заново
        [void]$sb.Append("$($r.kind)~$($r.icon)~$($r.title)~$($r.sub)~$v~$($r.max)~$($r.btn)~$($r.tone)~$((@($r.opts)) -join ',');")
    }
    return $sb.ToString()
}

function Rebuild-List {
    param($St)
    $sig = Get-RowsSig $St
    if ($sig -eq $script:RowsSig) { return }
    $script:RowsSig = $sig
    $pageKey = "$($St.page)|$($St.tab)|$($St.title)|$($St.variant)"
    $same = ($pageKey -eq $script:PageKey)
    $off = 0
    if ($same) { $off = $script:Scroll.VerticalOffset }
    $rows = @($St.rows)
    if (-not $same) {
        $script:PageKey = $pageKey
        $script:InputVals = @{}
        for ($i = 0; $i -lt $rows.Count; $i++) {
            if ([int]$rows[$i].kind -eq 8) { $script:InputVals[[string]$i] = [string]$rows[$i].text }
        }
        $script:FocusFirst = $true
    }
    # ключ всегда берётся у движка (его можно стереть кнопкой, и старый рисунок не должен вернуться)
    for ($i = 0; $i -lt $rows.Count; $i++) {
        if ([int]$rows[$i].kind -eq 10) { $script:InputVals[[string]$i] = [string]$rows[$i].text }
    }
    $script:FirstInput = $null
    $script:Sliders = @{}
    $script:ListHost.Children.Clear()
    if ([string]$St.page -eq 'settings') { [void]$script:ListHost.Children.Add((New-TabBar ([int]$St.tab))) }
    if ([string]$St.page -eq 'settings' -and [int]$St.tab -eq 1) {
        Build-Appearance
    } else {
        foreach ($l in @($St.lines)) {
            $t = New-Text ([string]$l) 12.5 'Normal' 'dim'
            $t.Margin = New-Object System.Windows.Thickness 2, 0, 0, 8
            [void]$script:ListHost.Children.Add($t)
        }
        for ($i = 0; $i -lt $rows.Count; $i++) {
            $el = New-RowElement $rows[$i] $i
            if ($el) { [void]$script:ListHost.Children.Add($el) }
        }
    }
    $script:Scroll.UpdateLayout()
    $script:Scroll.ScrollToVerticalOffset($off)
    if ($script:FocusFirst -and $script:FirstInput) {
        [void]$script:FirstInput.Focus()
    }
    $script:FocusFirst = $false
}

function New-Chip {
    param([string]$Text, [string]$DotHex, [bool]$UseAccent)
    $b = New-Object System.Windows.Controls.Border
    $b.CornerRadius = New-Object System.Windows.CornerRadius 11
    $b.Background = Br '#2AFFFFFF'
    $b.Padding = New-Object System.Windows.Thickness 10, 5, 12, 5
    $b.Margin = New-Object System.Windows.Thickness 4
    $sp = New-Object System.Windows.Controls.StackPanel
    $sp.Orientation = 'Horizontal'
    $dot = New-Object System.Windows.Shapes.Ellipse
    $dot.Width = 7
    $dot.Height = 7
    $dot.Margin = New-Object System.Windows.Thickness 0, 0, 7, 0
    $dot.VerticalAlignment = 'Center'
    if ($UseAccent) { $dot.SetResourceReference([System.Windows.Shapes.Shape]::FillProperty, 'Accent') } else { $dot.Fill = Br $DotHex }
    [void]$sp.Children.Add($dot)
    $t = New-Text $Text 11.5 'Normal'
    $t.TextWrapping = 'NoWrap'
    [void]$sp.Children.Add($t)
    $b.Child = $sp
    return $b
}

function Update-Right {
    $st = $script:St
    if (-not $st) { return }
    $on = [bool]$st.powerOn
    $busy = [bool]$st.busy
    $recon = [bool]$st.reconnecting
    $script:View.Connected = $on
    $script:View.Busy = ($busy -or $recon)
    $phase = $script:View.Phase

    $title = ''
    $sub = ''
    $mode = 'dim'
    if ($phase -eq 1) { $title = 'Коллапс ядра…'; $mode = 'accent' }
    elseif ($phase -eq 3) { $title = 'Испарение дыры…'; $mode = 'accent' }
    elseif ($recon) { $title = 'Переподключение…'; $sub = 'Нажмите на дыру или X, чтобы отменить'; $mode = 'text' }
    elseif ($busy -and -not $on) { $title = 'Подключение…'; $sub = [string]$st.status; $mode = 'text' }
    elseif ($on) {
        $title = 'Подключено'
        $mode = 'white'
        $sub = [string]$st.device
        if ($st.deviceIp) { $sub = "$sub · $($st.deviceIp)" }
    } else {
        $title = 'Не подключено'
        $sub = 'Нажмите на звезду: её ядро схлопнётся в чёрную дыру'
    }
    $script:RightTitle.Text = $title
    $script:RightSub.Text = $sub
    switch ($mode) {
        'accent' { $script:RightTitle.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'Accent') }
        'white' { $script:RightTitle.Foreground = Br '#FFFFFFFF' }
        'text' { $script:RightTitle.Foreground = Br '#FFF5EDE4' }
        default { $script:RightTitle.SetResourceReference([System.Windows.Controls.TextBlock]::ForegroundProperty, 'TextDim') }
    }

    # строка показателей связи
    $liveText = ''
    $liveHex = '#FFA3968B'
    if ($on -and $phase -eq 2 -and $st.live -and [bool]$st.live.have) {
        $lv = $st.live
        if ([bool]$lv.timeout) { $p = 'TIMEOUT' } else { $p = "$($lv.ping) мс" }
        $liveText = $p
        if ([bool]$lv.rate) { $liveText += " · ↓ $($lv.down) · ↑ $($lv.up)" }
        $liveText += " · потери $($lv.loss)%"
        $tone = [int]$lv.tone
        if ($tone -ge 1 -and $tone -le 3) { $liveHex = $script:ToneColors[$tone] }
    }
    $script:RightLive.Text = $liveText
    $script:RightLive.Foreground = Br $liveHex

    # чипы под статусом
    $chipsOn = ($on -and $phase -eq 2)
    $q = ''
    if ($st.qualityNames) { $q = [string]@($st.qualityNames)[[int]$st.quality] }
    $sig = "$chipsOn|$($st.tunnel)|$q|$($script:AccentHex)"
    if ($sig -ne $script:ChipsSig) {
        $script:ChipsSig = $sig
        $script:Chips.Children.Clear()
        if ($chipsOn) {
            $tunHex = '#FFA3968B'
            if ([string]$st.tunnel -eq 'вкл') { $tunHex = '#FF3CDC82' } elseif ([string]$st.tunnel -eq 'упал') { $tunHex = '#FFFF5A5A' }
            [void]$script:Chips.Children.Add((New-Chip ("Туннель: " + [string]$st.tunnel) $tunHex $false))
            [void]$script:Chips.Children.Add((New-Chip ("Профиль: " + $q) '#FFFFFFFF' $true))
        }
    }
}

function Update-Overlay {
    $st = $script:St
    if ([bool]$st.busy) {
        $script:Overlay.Visibility = 'Visible'
        $script:OvStatus.Text = [string]$st.status
        $total = [int]$st.progTotal
        if ($total -gt 0) {
            if ($script:OvAnimOn) {
                $script:OvBar.BeginAnimation([System.Windows.FrameworkElement]::MarginProperty, $null)
                $script:OvAnimOn = $false
            }
            $script:OvBar.Margin = New-Object System.Windows.Thickness 0
            $frac = [Math]::Max(0.0, [Math]::Min(1.0, [double]$st.progDone / [double]$total))
            $script:OvBar.Width = [Math]::Max(6.0, 260.0 * $frac)
        } elseif (-not $script:OvAnimOn) {
            $script:OvBar.Width = 80
            $a = New-Object System.Windows.Media.Animation.ThicknessAnimation
            $a.From = New-Object System.Windows.Thickness 0, 0, 0, 0
            $a.To = New-Object System.Windows.Thickness 180, 0, 0, 0
            $a.Duration = New-Object System.Windows.Duration ([TimeSpan]::FromSeconds(1.0))
            $a.AutoReverse = $true
            $a.RepeatBehavior = [System.Windows.Media.Animation.RepeatBehavior]::Forever
            $script:OvBar.BeginAnimation([System.Windows.FrameworkElement]::MarginProperty, $a)
            $script:OvAnimOn = $true
        }
    } else {
        $script:Overlay.Visibility = 'Collapsed'
        if ($script:OvAnimOn) {
            $script:OvBar.BeginAnimation([System.Windows.FrameworkElement]::MarginProperty, $null)
            $script:OvAnimOn = $false
        }
    }
}

# положение ползунков берётся из состояния движка, но не во время перетаскивания
function Sync-Sliders {
    param($St)
    if (([DateTime]::UtcNow - $script:SliderEditAt).TotalSeconds -lt 1.5) { return }
    $rows = @($St.rows)
    for ($i = 0; $i -lt $rows.Count; $i++) {
        if ([int]$rows[$i].kind -ne 9) { continue }
        $sl = $script:Sliders[[string]$rows[$i].key]
        if ($sl -and -not $sl.IsMouseCaptureWithin) {
            $want = [int]$rows[$i].val
            if ([int][Math]::Round($sl.Value) -ne $want) {
                $script:SyncingSlider = $true
                $sl.Value = [double]$want
                $sl.Tag.Label.Text = "$want %"
                $script:SyncingSlider = $false
            }
        }
    }
}

# громкость процесса scrcpy в микшере Windows: применяется, когда у scrcpy появилась аудиосессия
function Sync-PcVolume {
    $st = $script:St
    if (-not $script:AudioOk -or -not $st) { return }
    $procId = [int]$st.scrcpyPid
    if ($procId -le 0 -or -not [bool]$st.audio) { $script:PcPid = 0; return }
    if ($procId -ne $script:PcPid) {
        $script:PcPid = $procId
        $script:PcTries = 0
        $script:PcDone = $false
    }
    if ($script:PcDone) { return }
    $script:PcTries++
    if ($script:PcTries -gt 200) { $script:PcDone = $true; return }
    if (($script:PcTries % 5) -ne 1) { return }
    try {
        $n = [ScrcpyUi.AudioCtl]::SetVolume($procId, [single]([int]$st.settings.pcVolume / 100.0))
        if ($n -gt 0) { $script:PcDone = $true }
    } catch { }
}

function Apply-State {
    param($St)
    $script:St = $St
    if ([bool]$St.quit) { Exit-App $false; return }
    if ($null -eq $script:ShowSeq) { $script:ShowSeq = $St.showSeq }
    elseif ($St.showSeq -ne $script:ShowSeq) { $script:ShowSeq = $St.showSeq; Show-Window }

    Sync-Settings $St.settings

    $script:TitleTxt.Text = [string]$St.title
    $sub = [string]$St.subtitle
    $script:SubTxt.Text = $sub
    if ($sub) { $script:SubTxt.Visibility = 'Visible' } else { $script:SubTxt.Visibility = 'Collapsed' }
    if ([bool]$St.canBack) { $script:BtnBack.Visibility = 'Visible' } else { $script:BtnBack.Visibility = 'Collapsed' }
    if ([string]$St.page -eq 'home') { $script:HintTxt.Text = 'U пуск · S без разблок. · Q качество · X стоп · T настройки' }
    else { $script:HintTxt.Text = 'Esc — назад' }

    Rebuild-List $St
    Sync-Sliders $St
    Update-Overlay

    $toast = [string]$St.toast
    if ($toast) {
        $script:ToastTxt.Text = $toast
        $script:Toast.Visibility = 'Visible'
    } else {
        $script:Toast.Visibility = 'Collapsed'
    }
}

function Poll {
    try {
        $raw = Invoke-Api 'GET' '/state'
    } catch {
        $script:Fails++
        if ($script:Fails -ge 10) { Exit-App $false }
        return
    }
    $script:Fails = 0
    if ($raw -eq $script:LastRaw) { return }
    $script:LastRaw = $raw
    $st = $raw | ConvertFrom-Json
    # ошибка при отрисовке не должна ронять окно: она пишется в журнал, окно продолжает работать
    try {
        Apply-State $st
    } catch {
        Write-UiLog ("Apply-State: " + [string]$_ + " | " + $_.InvocationInfo.PositionMessage)
    }
}

function Tick {
    Poll
    if ($script:Exiting) { return }
    Update-Right
    Sync-PcVolume
    $visible = ($win.IsVisible -and $win.WindowState -ne [System.Windows.WindowState]::Minimized)
    $script:View.Running = $visible
    # окно скрыто в трее, а сессия закончилась - работать дальше незачем
    if (-not $win.IsVisible -and $script:St -and -not [bool]$script:St.keepAlive) {
        $script:HiddenTicks++
        if ($script:HiddenTicks -ge 25) { Exit-App $true }
    } else {
        $script:HiddenTicks = 0
    }
}

# ---------------------------------------------------------------- события окна

$script:App = New-Object System.Windows.Application
$script:App.ShutdownMode = [System.Windows.ShutdownMode]::OnExplicitShutdown
$script:App.Add_DispatcherUnhandledException({
    Write-UiLog ([string]$args[1].Exception)
    $args[1].Handled = $true
})

$script:Timer = New-Object System.Windows.Threading.DispatcherTimer
$script:Timer.Interval = [TimeSpan]::FromMilliseconds(120)
$script:Timer.Add_Tick({ Tick })

$script:SliderTimer = New-Object System.Windows.Threading.DispatcherTimer
$script:SliderTimer.Interval = [TimeSpan]::FromMilliseconds(140)
$script:SliderTimer.Add_Tick({ Flush-Sliders })

$script:FlushTimer = New-Object System.Windows.Threading.DispatcherTimer
$script:FlushTimer.Interval = [TimeSpan]::FromMilliseconds(350)
$script:FlushTimer.Add_Tick({ Flush-Sets })

$script:HeaderBar.Add_MouseLeftButtonDown({
    try { $win.DragMove() } catch { }
})
$script:BtnMin.Add_Click({ $win.WindowState = [System.Windows.WindowState]::Minimized })
$script:BtnClose.Add_Click({ $win.Close() })
$script:BtnGear.Add_Click({
    if ($script:St -and [string]$script:St.page -eq 'settings') { [void](Send-Cmd @{ cmd = 'page'; page = 'home' }) }
    else { [void](Send-Cmd @{ cmd = 'page'; page = 'settings'; tab = 0 }) }
})
$script:BtnBack.Add_Click({ [void](Send-Cmd @{ cmd = 'back' }) })
$script:OvCancel.Add_Click({ [void](Send-Cmd @{ cmd = 'cancel' }) })

$script:HoleHit.Add_MouseEnter({ $script:View.Hover = $true })
$script:HoleHit.Add_MouseLeave({ $script:View.Hover = $false })
$script:HoleHit.Add_MouseLeftButtonUp({
    if ($script:St -and -not [bool]$script:St.busy) { [void](Send-Cmd @{ cmd = 'power' }) }
})

$win.Add_PreviewKeyDown({
    param($s, $e)
    $f = [System.Windows.Input.Keyboard]::FocusedElement
    if ($f -is [System.Windows.Controls.TextBox] -or $f -is [System.Windows.Controls.PasswordBox]) { return }
    if ([System.Windows.Input.Keyboard]::Modifiers -ne [System.Windows.Input.ModifierKeys]::None) { return }
    $k = $e.Key.ToString()
    if ($k -eq 'Escape') {
        if ($script:St -and [bool]$script:St.busy) { [void](Send-Cmd @{ cmd = 'cancel' }) }
        elseif ($script:St -and [bool]$script:St.canBack) { [void](Send-Cmd @{ cmd = 'back' }) }
        $e.Handled = $true
    } elseif ($k.Length -eq 1 -and 'QSTDXUONHRP'.Contains($k)) {
        [void](Send-Cmd @{ cmd = 'key'; key = $k })
        $e.Handled = $true
    }
})

$win.Add_Closing({
    param($s, $e)
    if ($script:Exiting) { return }
    $keep = ($script:St -and [bool]$script:St.keepAlive)
    if ($keep) {
        # сессия работает: окно просто прячется, движок и scrcpy продолжают работу
        $e.Cancel = $true
        $win.Hide()
        try {
            $script:Tray.ShowBalloonTip(3500, 'scrcpy fork',
                'Окно закрыто, сессия продолжает работать. Значок в трее открывает окно.',
                [System.Windows.Forms.ToolTipIcon]::Info)
        } catch { }
        return
    }
    Exit-App $true
})

$win.Add_Loaded({ Layout-View })
$win.Add_ContentRendered({
    if (-not $script:HelloSent) {
        $script:HelloSent = $true
        [void](Send-Cmd @{ cmd = 'hello' })
    }
})

# ---------------------------------------------------------------- значок в трее

$script:Tray = New-Object System.Windows.Forms.NotifyIcon
$script:Tray.Icon = $script:AppIcon
$script:Tray.Text = 'scrcpy fork'
$script:Tray.Visible = $true
$menu = New-Object System.Windows.Forms.ContextMenuStrip
$miOpen = $menu.Items.Add('Открыть окно')
$miOpen.Add_Click({ Show-Window })
$miStop = $menu.Items.Add('Остановить scrcpy')
$miStop.Add_Click({ [void](Send-Cmd @{ cmd = 'key'; key = 'X' }) })
[void]$menu.Items.Add('-')
$miQuit = $menu.Items.Add('Выход (остановит сессию)')
$miQuit.Add_Click({ Exit-App $true })
$script:Tray.ContextMenuStrip = $menu
$script:Tray.Add_MouseClick({
    if ($args[1].Button -eq [System.Windows.Forms.MouseButtons]::Left) { Show-Window }
})

# ---------------------------------------------------------------- запуск

Apply-Appearance
Poll
$script:Timer.Start()
[void]$script:App.Run($win)
try { $script:Tray.Visible = $false; $script:Tray.Dispose() } catch { }
exit 0

} catch {
    Write-UiLog ([string]$_ + " | " + $_.InvocationInfo.PositionMessage)
    Stop-WithError ([string]$_.Exception.Message)
}
