using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Globalization;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

internal sealed class RegionAVDForm : Form
{
    private static readonly Uri Service = new Uri("http://127.0.0.1:8840/");
    private readonly HttpClient local = new HttpClient(new HttpClientHandler { UseProxy = false })
        { BaseAddress = Service, Timeout = TimeSpan.FromSeconds(250) };
    private readonly string folder = AppDomain.CurrentDomain.BaseDirectory;
    private readonly TextBox sdk = new TextBox { Dock = DockStyle.Fill };
    private readonly TextBox proxy = new TextBox { Dock = DockStyle.Fill };
    private readonly TextBox exitIp = new TextBox { Dock = DockStyle.Fill };
    private readonly Label status = new Label { AutoSize = true, Text = "就绪" };
    private readonly TextBox details = new TextBox
    {
        Dock = DockStyle.Fill, Multiline = true, ReadOnly = true, ScrollBars = ScrollBars.Vertical, TabStop = false
    };
    private readonly List<Button> buttons = new List<Button>();
    private bool busy;
    private bool daemonReady;

    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    private static extern int SetCurrentProcessExplicitAppUserModelID(string appId);

    [STAThread]
    private static void Main(string[] args)
    {
        SetCurrentProcessExplicitAppUserModelID("RegionAVD.Desktop");
        ServicePointManager.SecurityProtocol |= SecurityProtocolType.Tls12;
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        Application.Run(new RegionAVDForm(args.Length == 1 ? args[0] : null));
    }

    private RegionAVDForm(string sdkArgument)
    {
        Text = "RegionAVD";
        Font = new Font("Segoe UI", 10F);
        StartPosition = FormStartPosition.CenterScreen;
        ClientSize = new Size(590, 405);
        MinimumSize = new Size(525, 380);
        string sdkHint = Path.Combine(folder, "android-sdk.txt");
        string builtSdk = File.Exists(sdkHint) ? File.ReadAllText(sdkHint).Trim() : null;
        sdk.Text = sdkArgument ?? Environment.GetEnvironmentVariable("ANDROID_HOME") ??
            (Directory.Exists(builtSdk) ? builtSdk : null) ??
            Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Android", "Sdk");
        string previousProxy = Path.Combine(folder, ".regionavd", "windows-proxy.txt");
        if (File.Exists(previousProxy)) proxy.Text = File.ReadAllText(previousProxy).Trim();

        var layout = new TableLayoutPanel
        {
            Dock = DockStyle.Fill, ColumnCount = 2, RowCount = 7, Padding = new Padding(14)
        };
        layout.ColumnStyles.Add(new ColumnStyle(SizeType.Absolute, 104));
        layout.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
        for (int n = 0; n < 6; n++) layout.RowStyles.Add(new RowStyle(SizeType.AutoSize));
        layout.RowStyles.Add(new RowStyle(SizeType.Percent, 100));
        Controls.Add(layout);

        var title = new Label
        {
            Text = "Android 模拟器地区测试", Font = new Font(Font.FontFamily, 16, FontStyle.Bold),
            AutoSize = true, Margin = new Padding(3, 0, 3, 12)
        };
        layout.Controls.Add(title, 0, 0);
        layout.SetColumnSpan(title, 2);
        AddField(layout, 1, "Android SDK", sdk);
        AddField(layout, 2, "HTTP 代理", proxy);
        AddField(layout, 3, "出口公网 IP", exitIp);
        layout.Controls.Add(status, 0, 5);
        layout.SetColumnSpan(status, 2);
        status.Margin = new Padding(3, 8, 3, 5);
        layout.Controls.Add(details, 0, 6);
        layout.SetColumnSpan(details, 2);
        details.Text = "HTTP 代理可留空。使用 Clash 或 Mihomo 时填写本机 HTTP 或 mixed 端口，例如 http://127.0.0.1:7890。";

        var actions = new FlowLayoutPanel { AutoSize = true, Dock = DockStyle.Fill };
        layout.Controls.Add(actions, 0, 4);
        layout.SetColumnSpan(actions, 2);
        AddButton(actions, "读取出口 IP", ReadExitIp);
        AddButton(actions, "启动 / 应用", StartOrApply);
        AddButton(actions, "读取状态", RefreshState);
        AddButton(actions, "停止模拟器", StopGuest);
        Shown += async delegate { await Run("读取服务状态…", RefreshStateOnOpen); };
        FormClosed += delegate { local.Dispose(); };
    }

    private static void AddField(TableLayoutPanel layout, int row, string caption, Control input)
    {
        layout.Controls.Add(new Label { Text = caption, Anchor = AnchorStyles.Left, AutoSize = true }, 0, row);
        layout.Controls.Add(input, 1, row);
    }

    private void AddButton(FlowLayoutPanel actions, string caption, Func<Task> action)
    {
        var button = new Button { Text = caption, AutoSize = true, MinimumSize = new Size(100, 29) };
        actions.Controls.Add(button);
        buttons.Add(button);
        button.Click += async delegate { await Run(caption + "…", action); };
    }

    private async Task Run(string label, Func<Task> action)
    {
        if (busy) return;
        busy = true;
        foreach (Button button in buttons) button.Enabled = false;
        sdk.Enabled = proxy.Enabled = exitIp.Enabled = false;
        status.Text = label;
        try { await action(); }
        catch (Exception error)
        {
            if (!IsDisposed)
            {
                status.Text = "操作失败";
                details.Text = error.Message;
                if (error.InnerException != null)
                    details.AppendText(Environment.NewLine + error.GetBaseException().Message);
            }
        }
        finally
        {
            busy = false;
            if (!IsDisposed)
            {
                foreach (Button button in buttons) button.Enabled = true;
                sdk.Enabled = proxy.Enabled = !daemonReady;
                exitIp.Enabled = true;
            }
        }
    }

    private Uri ProxyAddress()
    {
        string value = proxy.Text.Trim();
        if (value.Length == 0) return null;
        Uri address;
        if (!Uri.TryCreate(value, UriKind.Absolute, out address) ||
            address.Scheme != Uri.UriSchemeHttp || address.Host.Length == 0 ||
            address.UserInfo.Length != 0 || address.PathAndQuery != "/" || address.Fragment.Length != 0)
            throw new InvalidOperationException("填写 HTTP 代理地址，例如 http://127.0.0.1:7890。");
        return address;
    }

    private async Task ReadExitIp()
    {
        var address = ProxyAddress();
        using (var handler = new HttpClientHandler { UseProxy = address != null })
        {
            if (address != null) handler.Proxy = new WebProxy(address);
            using (var client = new HttpClient(handler, false) { Timeout = TimeSpan.FromSeconds(12) })
            {
                var result = Decode(await client.GetStringAsync("https://ipwho.is/?fields=success,ip,country_code,city"));
                IPAddress ip;
                if (Value(result, "success") != "True" || !IPAddress.TryParse(Value(result, "ip"), out ip))
                    throw new InvalidOperationException("查询服务未返回有效的公网 IP。");
                exitIp.Text = ip.ToString();
                status.Text = "已读取出口 IP";
                details.Text = Value(result, "country_code") + "  " + Value(result, "city");
            }
        }
    }

    private async Task StartOrApply()
    {
        IPAddress ip;
        if (!IPAddress.TryParse(exitIp.Text.Trim(), out ip))
            throw new InvalidOperationException("先输入实际出口公网 IP，或点击「读取出口 IP」。");
        var current = await ReadStateIfAvailable();
        if (current != null)
        {
            var payload = new JavaScriptSerializer().Serialize(new { exit_ip = ip.ToString() });
            using (var body = new StringContent(payload, Encoding.UTF8, "application/json"))
                await ShowResponse(await local.PostAsync("apply", body));
            return;
        }

        string executable = Path.Combine(folder, "regionavd.exe");
        string probe = Path.Combine(folder, "guest-probe.apk");
        if (!File.Exists(executable) || !File.Exists(probe))
            throw new InvalidOperationException("缺少 regionavd.exe 或 guest-probe.apk。请在项目目录运行 build-windows.ps1。");
        string sdkPath = Path.GetFullPath(sdk.Text.Trim());
        string data = Path.Combine(folder, ".regionavd");
        if (!File.Exists(Path.Combine(sdkPath, "emulator", "emulator.exe")))
            throw new InvalidOperationException("此 SDK 目录缺少 emulator.exe。请用 SDK Manager 安装 Android Emulator 和 API 35 Play Store 镜像。");

        var proxyAddress = ProxyAddress();
        string[] common = { "-sdk", sdkPath, "-work-dir", data };
        string avd = Path.Combine(data, "avd", "RegionAVD_API35.avd", "config.ini");
        status.Text = File.Exists(avd) ? "检查 WHPX…" : "检查 WHPX 并创建 Play Store AVD…";
        details.Clear();
        await RunTool(executable, Combine(File.Exists(avd) ? "check" : "create", common));
        status.Text = "启动模拟器并校验客机设置…";
        var arguments = new List<string>(Combine("start", common))
        { "-exit-ip", ip.ToString(), "-probe-apk", probe, "-log-file", Path.Combine(data, "regionavd.log") };
        var start = ProcessInfo(executable, arguments);
        if (proxyAddress != null)
        {
            string endpoint = proxyAddress.GetLeftPart(UriPartial.Authority);
            start.EnvironmentVariables["http_proxy"] = endpoint;
            start.EnvironmentVariables["https_proxy"] = endpoint;
        }
        var daemon = new Process { StartInfo = start };
        string latestError = "";
        var ready = new TaskCompletionSource<bool>();
        daemon.OutputDataReceived += delegate { };
        daemon.ErrorDataReceived += delegate(object sender, DataReceivedEventArgs e)
        {
            if (String.IsNullOrEmpty(e.Data)) return;
            try
            {
                var line = Decode(e.Data);
                if (Value(line, "msg") == "regionavd listening") ready.TrySetResult(true);
                string failure = Value(line, "error");
                if (failure.Length != 0) Interlocked.Exchange(ref latestError, failure);
            }
            catch (ArgumentException) { }
            catch (InvalidOperationException) { }
        };
        daemon.Start();
        daemon.BeginOutputReadLine();
        daemon.BeginErrorReadLine();
        await Task.Run(async delegate
        {
            var timer = Stopwatch.StartNew();
            while (!ready.Task.IsCompleted && !daemon.HasExited && timer.Elapsed < TimeSpan.FromMinutes(7))
                await Task.Delay(250);
            if (daemon.HasExited)
            {
                daemon.WaitForExit();
                throw new InvalidOperationException(latestError.Length == 0 ?
                    "RegionAVD 启动失败，请检查模拟器日志。" : latestError);
            }
            if (!ready.Task.IsCompleted)
                throw new InvalidOperationException("等待客机启动超时，请检查 .regionavd 里的模拟器日志。");
        });
        await RefreshState();
        try { File.WriteAllText(Path.Combine(data, "windows-proxy.txt"), proxy.Text.Trim()); }
        catch (IOException) { details.AppendText(Environment.NewLine + "无法保存代理地址供下次打开时使用。"); }
        catch (UnauthorizedAccessException) { details.AppendText(Environment.NewLine + "无法保存代理地址供下次打开时使用。"); }
    }

    private async Task<Dictionary<string, object>> ReadStateIfAvailable()
    {
        try
        {
            using (var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(18)))
            using (var response = await local.GetAsync("state", deadline.Token))
            {
                string text = await response.Content.ReadAsStringAsync();
                if (!response.IsSuccessStatusCode) throw new InvalidOperationException(ErrorMessage(text));
                var content = Decode(text);
                if (!content.ContainsKey("consistency") || !content.ContainsKey("observed"))
                    throw new InvalidOperationException("本地端口 8840 上的服务未返回 RegionAVD 状态。");
                daemonReady = true;
                return content;
            }
        }
        catch (HttpRequestException) { daemonReady = false; return null; }
        catch (TaskCanceledException) { throw new InvalidOperationException("RegionAVD 正忙或无响应，稍后重试。"); }
    }

    private async Task RefreshStateOnOpen()
    {
        var state = await ReadStateIfAvailable();
        if (state != null) ShowState(state);
        else status.Text = "服务尚未启动";
    }

    private async Task RefreshState()
    {
        var state = await ReadStateIfAvailable();
        if (state == null) throw new InvalidOperationException("请先启动 RegionAVD。");
        ShowState(state);
    }

    private async Task StopGuest()
    {
        if (await ReadStateIfAvailable() == null)
        {
            status.Text = "服务尚未启动";
            return;
        }
        await ShowResponse(await local.PostAsync("reset", null));
    }

    private async Task ShowResponse(HttpResponseMessage response)
    {
        using (response)
        {
            string content = await response.Content.ReadAsStringAsync();
            if (!response.IsSuccessStatusCode) throw new InvalidOperationException(ErrorMessage(content));
            ShowState(Decode(content));
        }
    }

    private void ShowState(Dictionary<string, object> state)
    {
        var desired = Child(state, "desired");
        var observed = Child(state, "observed");
        var reading = Child(observed, "gps");
        string decision = Value(state, "consistency");
        status.Text = decision == "consistent" ? "一致性校验通过" :
            decision == "unconfigured" ? "模拟器已停止，服务就绪" : "客机状态 · " + decision;
        details.Text = String.Join(Environment.NewLine, new[] {
            "出口 IP    " + Value(Child(desired, "lookup"), "exit_ip"),
            "时区          " + Value(observed, "timezone"),
            "语言          " + Value(observed, "locale"),
            "GPS           " + Value(reading, "latitude") + "  " + Value(reading, "longitude"),
            "城市          " + Value(desired, "gps_city"),
            "一致性       " + decision
        });
        var diff = state.ContainsKey("differences") ? state["differences"] as System.Collections.IEnumerable : null;
        if (diff != null)
            foreach (object entry in diff)
            {
                var item = entry as Dictionary<string, object>;
                if (item != null)
                    details.AppendText(Environment.NewLine + Value(item, "field") + " · " + Value(item, "kind"));
            }
        var failure = Child(state, "last_apply_error");
        if (failure != null)
            details.AppendText(Environment.NewLine + Value(failure, "message"));
    }

    private ProcessStartInfo ProcessInfo(string executable, IEnumerable<string> arguments)
    {
        var args = new List<string>();
        foreach (string value in arguments) args.Add(Quote(value));
        return new ProcessStartInfo(executable, String.Join(" ", args))
        {
            WorkingDirectory = folder, CreateNoWindow = true, UseShellExecute = false,
            RedirectStandardOutput = true, RedirectStandardError = true,
            StandardOutputEncoding = Encoding.UTF8, StandardErrorEncoding = Encoding.UTF8
        };
    }

    private async Task RunTool(string executable, string[] arguments)
    {
        using (var process = Process.Start(ProcessInfo(executable, arguments)))
        {
            Task<string> output = process.StandardOutput.ReadToEndAsync();
            Task<string> error = process.StandardError.ReadToEndAsync();
            await Task.Run(() => process.WaitForExit());
            if (process.ExitCode != 0)
            {
                string description = await error;
                foreach (string line in description.Split('\n'))
                {
                    string text = ErrorMessage(line.Trim());
                    if (text.Length != 0 && text != line.Trim())
                        throw new InvalidOperationException(text);
                }
                throw new InvalidOperationException((description + await output).Trim());
            }
        }
    }

    private static string[] Combine(string first, string[] rest)
    {
        var args = new List<string> { first };
        args.AddRange(rest);
        return args.ToArray();
    }

    private static Dictionary<string, object> Decode(string text)
    {
        return new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(text);
    }

    private static Dictionary<string, object> Child(Dictionary<string, object> parent, string key)
    {
        object value;
        return parent != null && parent.TryGetValue(key, out value) ? value as Dictionary<string, object> : null;
    }

    private static string Value(Dictionary<string, object> parent, string key)
    {
        object value;
        return parent != null && parent.TryGetValue(key, out value)
            ? Convert.ToString(value, CultureInfo.InvariantCulture) : "";
    }

    private static string ErrorMessage(string text)
    {
        try
        {
            var data = Decode(text);
            var structured = Child(data, "error");
            if (structured != null) return Value(structured, "message");
            string message = Value(data, "error");
            return message.Length == 0 ? text : message;
        }
        catch (ArgumentException) { return text; }
        catch (InvalidOperationException) { return text; }
    }

    private static string Quote(string value)
    {
        var result = new StringBuilder("\"");
        int slashes = 0;
        foreach (char ch in value)
        {
            if (ch == '\\') { slashes++; continue; }
            result.Append('\\', ch == '"' ? slashes * 2 + 1 : slashes);
            result.Append(ch);
            slashes = 0;
        }
        return result.Append('\\', slashes * 2).Append('"').ToString();
    }
}
