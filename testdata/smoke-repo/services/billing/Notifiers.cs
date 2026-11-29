namespace Acme.Billing;

public class EmailNotifier
{
    public void Notify(string customer, string body) { /* SMTP */ }
}

public class SmsNotifier
{
    public void Notify(string customer, string body) { /* SMS gateway */ }
}

public class SlackNotifier
{
    public void Notify(string customer, string body) { /* Slack webhook */ }
}

public class WebhookNotifier
{
    public void Notify(string customer, string body) { /* HTTP POST */ }
}

public class PushNotifier
{
    public void Notify(string customer, string body) { /* mobile push */ }
}

public class AuditNotifier
{
    public void Notify(string customer, string body) { /* audit log */ }
}
