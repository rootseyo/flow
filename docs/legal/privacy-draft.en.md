# BrightFlow Privacy Policy

> Draft, not published and not reviewed by a lawyer. English version of `privacy-draft.ko.md`; change both together. The open points are listed in the Korean draft.

Effective date: (to be decided) · Version: (to be decided)

BrightNetworks (브라이트네트웍스, "we") processes the personal data of users of BrightFlow (https://app.brightnetworks.kr, the "Service") under the Personal Information Protection Act of the Republic of Korea ("PIPA"). This policy explains what we process and why. This English version is provided for convenience. If it differs from the Korean version, the Korean version prevails.

## 1. Personal data we process

| Category | Data | Source |
| --- | --- | --- |
| Account | Email address, name, password (stored only as an irreversible hash), accepted policy versions and time | Entered by the user at email sign-up |
| Account | Google account identifier, email address, name | Provided by Google when signing up or in with Google |
| Account | Workspace membership, role, account status, sign-up time, last sign-in time | Created while using the Service |
| Invitations | Invited person's email address, role, who invited them, times of invitation and acceptance | Entered by a workspace administrator |
| Authentication | Session identifiers, sign-in codes, and email verification, password reset and invitation link values (all stored only as irreversible hashes); temporary values for signing in and authorizing external services | Created at sign-in, sign-up, invitation and authorization |
| Service use | Workflow definitions and drafts, run inputs, requests and results of each step, who started a run and when | Created or run by users, or run by triggers they set up |
| Approvals | Title and text of the request, approvers, decision, who decided and when, comment | Runs of and decisions in workflows with an approval step |
| Jira Cloud connection | Site address and Cloud ID, encrypted access and refresh tokens (for service accounts, the client ID and encrypted client secret), time zone of the connected account, connection status | The user authorizes or registers a Jira Cloud connection |
| Jira Data Center connection | Site address, OAuth client ID, encrypted client secret, refresh token and access token, user key and time zone of the connected account, connection status | Existing connections only; new ones are not accepted |
| Jira content | Issue data retrieved from Jira (issue key and ID, summary, status, values of and changes to the fields the user selects); names, Atlassian account IDs and email addresses of Jira users in fields such as assignee (email addresses only where Jira provides them); API request statistics | Triggers and actions the user sets up |
| Confluence Cloud connection | Cloud ID, OAuth client ID, encrypted client secret and access token, titles and bodies of pages and comments created by workflows, page IDs | The user registers a Confluence connection or runs an action |
| Gmail connection | Email address of the Google account that authorized the connection, encrypted refresh and access tokens, recipients, subject and body of emails sent by workflows | The user authorizes a Gmail connection or runs an action |
| HTTP requests and webhooks | Registered address and encrypted credentials, requests sent and responses received, content received by webhook | The user registers a connection or runs an action, or an external system calls the webhook |
| AI agents | Name, AI service and model, system prompt, encrypted API key and a part of the key, and for each call the prompt sent, the answer received, usage and time | An administrator registers an AI agent; the agent is tested or called by a workflow |
| Machine agents | Agent name and labels, names of allowed tasks, operating system and processor type, version, whether remote commands are allowed, time of last contact, public key (the private key stays on the agent's machine), and credentials of older agents and one-time install codes (stored only as irreversible hashes) | An administrator registers an agent; the installed agent contacts the Service |
| Machine agent runs | Command or task name, who ran it, passkey approval signature, exit code, start and end times, the last 16 KB of standard output and error | An administrator runs a command or a workflow step runs on an agent |
| Passkeys for signing commands | Passkey name, public key and credential ID, administrator who registered it, time (fingerprint or face data never leaves the device and is not received by the Service) | An administrator registers a passkey |
| Operations | Audit records (who changed or decided what, invited email addresses, names of deleted workflows, agent commands that were run), error records | Created while using the Service |
| Access | IP address, time, request path, browser information and similar access logs | Web server (nginx) and Cloudflare |

Jira issues, Confluence pages, emails, webhooks, approval requests, AI prompts and the output of commands run by agents may contain information about other people in the user's organization. Users must connect and run only what they are entitled to process with BrightFlow.

When we offer paid plans with payment, we will add the payment data and the payment processor to this policy and give notice.

## 2. Purposes

- Sign-up, email verification, sign-in and sign-in codes, password reset and workspace invitations
- Providing the Service, including building and running workflows, approval requests and decisions, and connecting external services, AI services and agents
- Sending emails about approval requests and failed runs
- Providing approval and execution reports and usage figures to workspace administrators
- Calculating charges and refunds for paid services
- Preventing abuse, responding to security incidents and analysing failures
- Operating statistics (aggregate figures such as numbers of sign-ups and runs)

## 3. Retention

| Data | Period |
| --- | --- |
| Account data | Until the account is deleted |
| Workspaces, workflows, run and approval records, audit records, invitation records | Until the workspace is deleted. Run and approval records are also deleted with their workflow |
| External service connections and credentials | Until the connection or the workspace is deleted |
| Events retrieved from Jira and received webhooks | 90 days after collection. The input of a run started by an event is kept as long as the run record |
| Latest values of Jira issues, kept to detect changes | Until the polling start point is reset, or the connection or workspace is deleted |
| Polling run records | 30 days |
| API request statistics (hourly totals) | 400 days |
| AI agent settings and API keys | Until the AI agent or the workspace is deleted |
| AI call records (prompts and answers) | 90 days, or until the AI agent is deleted. Answers used in a workflow are kept as long as the run record |
| Machine agent registration and contact status | Until the agent's registration is removed or the workspace is deleted |
| Commands run from the Agents page and their output | The 50 most recent per agent. The command also remains in the audit records |
| Agent tasks run by workflows and their output | As long as the run record |
| Passkeys for signing commands | Until an administrator removes them or the workspace is deleted |
| Sign-in sessions | 12 hours |
| Sign-in codes and temporary values for signing in and authorizing connections | Valid for 10 minutes, deleted at the next clean-up after expiry |
| Email verification and password reset links | Valid for 24 hours and 1 hour respectively (deleted from 7 days after expiry) |
| Invitation links | Valid for 7 days |
| Web server access logs | Up to 15 days |
| Database backups | Up to 15 days |

Where paid services are used, the Act on the Consumer Protection in Electronic Commerce of the Republic of Korea requires us to keep records of contracts and withdrawals and records of payment and supply for 5 years, and records of consumer complaints and disputes for 3 years. We keep other data for as long as applicable law requires.

## 4. Disclosure to third parties and transfers on the user's instructions

We do not sell personal data or provide it to third parties for our own purposes.

When users set up connections and workflows, the Service sends data on their instructions as follows. The recipient's own terms and privacy policy apply to what it receives.

| Recipient | Data sent | When |
| --- | --- | --- |
| Jira and Confluence sites the user connects (Atlassian) | Issue search conditions and changes, comments, titles and bodies of pages | When a trigger is checked or a workflow runs an action |
| Google LLC and the recipients the user specifies | Recipients, subject and body of emails sent through a Gmail connection | When a workflow sends an email |
| The AI service the user chooses (Anthropic, OpenAI or Google Gemini) | System prompt and prompt, including content the user puts in them, such as Jira issue data | When an AI agent is tested or called by a workflow. Requests use the API key the user registered |
| HTTP addresses the user specifies | Request body and the credentials the user registered | When a workflow makes an HTTP request |
| Machine agents the user installs | The task or command to run and its input | When an administrator or a workflow runs it |

If no AI agent is registered, no data is sent to AI services. The servers of these services may be outside Korea, for example in the United States.

Members of the same workspace can see workflows, run records, approvals and other members' names and email addresses, depending on their role. Administrators can download approval and execution reports; each download is recorded in the audit records.

When Jira Cloud is connected, Atlassian's developer rules require us to report to Atlassian periodically (every 7 days by default) the Atlassian account IDs of the Jira users whose personal data the Service stores, and when that data was retrieved. Names and email addresses are not sent.

## 5. Processors and transfers outside Korea

We entrust the following processing that is needed to provide the Service. Personal data is transferred outside Korea in the course of it. The basis is Article 28-8(1)3 of PIPA (entrusted processing or storage needed to perform a contract).

| Processor (contact) | Task | Country | Time and method | Data | Retention |
| --- | --- | --- | --- | --- | --- |
| Cloudflare, Inc. (www.cloudflare.com/privacypolicy) | Relaying web traffic, security (TLS) | United States and countries with Cloudflare data centers | Over the network on each access to the Service | Access logs, data exchanged while using the Service | As set out in Cloudflare's privacy policy |
| Plus Five Five, Inc. (Resend) (resend.com/legal/privacy-policy) | Sending email | United States | Over the network whenever an email is sent | Recipient's email address, subject and body | 30 days after sending (may vary by plan) |

The emails sent through Resend are sign-up verification, sign-in codes, password resets, email address changes, workspace invitations, approval requests and failed-run notices. They may contain one-time links or codes, the inviter's email address, workspace and workflow names, the title of an approval request and run error codes. The text of an approval request is not included. Emails that users send through a Gmail connection do not pass through Resend.

Users may refuse these transfers through the contact in section 10. Both tasks are essential for reaching the Service and verifying identity, so a user who refuses cannot use the Service and the account will be deleted.

When a user signs in with Google, Google LLC authenticates the user, and BrightFlow receives only the identifier, email address and name from Google.

When a user authorizes a Gmail connection, BrightFlow receives from Google only permission to send email (gmail.send) and the account's email address. It does not read the mailbox or access received email. BrightFlow's use of information received from Google APIs will adhere to the Google API Services User Data Policy, including the Limited Use requirements.

The Service's servers and database are on servers operated by us in the Republic of Korea.

## 6. Deletion

Events, AI call records and statistics past their retention period are deleted automatically every day. Electronic files are deleted in a way that prevents recovery.

When Atlassian tells us that an account was closed or its data changed, we erase that person's name, email address and account ID from events, the latest values of issues and finished run records. Runs in progress are erased after they end. For closed accounts we keep only an irreversible hash of the account ID, to recognise the account if it is retrieved again.

Users can delete their account on the Account page. A user who belongs to a workspace with other members must leave that workspace first. Deleting the account immediately deletes the account and, for workspaces the user was alone in, their workflows, run records, connections, stored credentials and event records.

If another workspace the user formerly belonged to still holds workflows they published or runs they started, we delete the account's email address, name, password and sign-in data and keep only an identifier that does not show who it was. Screens and reports show "Deleted account". Email addresses in that workspace's invitation and audit records, and anything users wrote themselves in approval comments or workflows, are kept for that workspace's retention period.

The database is backed up every day and before updates of the Service. Backups are deleted after at most 15 days, so deleted data may remain in backups until then.

## 7. Your rights

Users may at any time request access to, correction of, deletion of, or suspension of the processing of their personal data. Changing the name or password and deleting the account can be done on the Account page. For other requests, contact the privacy officer below and we will act without delay.

People who are not BrightFlow users but whose information is contained in Jira issues or other content connected by a user may use the same contact. We will inform the administrator of the workspace concerned and handle the request together.

Children under 14 may not sign up, and we do not collect personal data of children under 14.

## 8. Security measures

- Client secrets, access tokens and refresh tokens of external services and API keys of AI services are stored encrypted with AES-256-GCM and are never shown in full on screens, in the API or in logs.
- Authorization of external services uses one-time state values and can be completed only in the browser that started it.
- Password sign-ins are confirmed with a 6-digit code sent by email.
- Session values are stored only as hashes, and cookies use the HttpOnly and Secure attributes.
- All external communication is encrypted with TLS, and certificate verification is never turned off.
- We operate access control per workspace, role-based permissions and audit records of administrative actions.
- Machine agents only make outgoing connections to the Service and open no incoming ports on the machine.
- Remote commands that administrators run directly from the Agents page run only if the machine's administrator allowed them at installation, and the agent itself verifies the administrator's passkey signature.
- Operator functions are reachable only through an internal path that is not exposed to the internet, with a separate authentication token.

## 9. Cookies and browser storage

The Service uses only a session cookie to keep users signed in and temporary 10-minute cookies that protect signing in and authorizing external services. Display settings such as language, theme and list view are stored in the user's browser. If a user arrives by an invitation link, the invitation value is stored in that tab until the invitation is completed. We do not use cookies for advertising or analytics.

## 10. Privacy officer

- Name and position: 김세연 (Representative)
- Contact: root.seyo@gmail.com

For reports or advice about privacy infringements in Korea, contact the Privacy Infringement Report Center (privacy.kisa.or.kr, dial 118 in Korea) or the Personal Information Dispute Mediation Committee (www.kopico.go.kr, 1833-6972).

## 11. Changes to this policy

We announce changes to this policy in the Service 7 days before they take effect (30 days for material changes) and ask users to accept the new version when they sign in.

This revision adds email delivery by Resend, AI agents and machine agents, approval records, webhooks and HTTP requests, invitation data, and the account IDs and email addresses of Jira users, and states retention periods in more detail.

This policy takes effect on (to be decided).
