# BrightFlow for Atlassian: Privacy Policy

> Source of https://app.brightnetworks.kr/atlassian/privacy, rendered by `python3 scripts/render-legal.py`. Keep `atlassian-privacy.ko.md` in step. Based on the implementation of 2026-12-30; not legally reviewed. It must stay consistent with the general policy (`privacy.ko.md`).

Effective date: 30 December 2026 · Version: 2026-12-30

This policy explains how BrightNetworks (브라이트네트웍스, "we") handles data from Atlassian products when you connect them to BrightFlow (https://app.brightnetworks.kr, the "Service"), a workflow automation service. It adds detail to the [BrightFlow Privacy Policy](/privacy) (in Korean), which covers BrightFlow accounts and the rest of the Service.

BrightFlow is an independent product. It is not made, endorsed or certified by Atlassian. Atlassian and Jira are trademarks of Atlassian.

## 1. Access you grant

You connect a Jira Cloud site by approving BrightFlow on Atlassian's own consent screen (OAuth 2.0). We never see your Atlassian password and do not ask for API tokens. BrightFlow can do only what the approving account may do in Jira.

| Permission | What BrightFlow uses it for |
| --- | --- |
| read:jira-work | Find and read issues, projects and fields for the triggers and steps you set up |
| write:jira-work | Change issues, move them to another status and add comments when a workflow says so |
| read:jira-user | Check the connection and read the time zone of the connected account |
| offline_access | Keep the connection working while you are not signed in, so that workflows can run |

## 2. Data we store

| Data | Details |
| --- | --- |
| Connection | Site address and Cloud ID, encrypted access and refresh tokens, time zone of the connected account, connection status. For a service account: client ID, encrypted client secret and access token |
| Issues | Issue key and ID, summary, status, and the values of and changes to the fields you select |
| People in issues | Name and Atlassian account ID of people in fields such as assignee, and their email address only where Jira provides it |
| Workflow runs | Input and results of each step, and the text of changes and comments written to Jira |
| Confluence, if you register it | Cloud ID, client ID, encrypted client secret and access token, titles and bodies of pages and comments that your workflows create, page IDs |
| Request statistics | Hourly numbers of API requests, errors and response times |

Issues may contain information about other people. Connect only sites whose data you are entitled to process with BrightFlow.

## 3. How we use it

We use this data to run the workflows you set up, show you their results, handle failures and keep the Service secure. We do not sell it or use it for advertising.

## 4. Who receives it

- Atlassian: the searches, changes and comments your workflows make in your own site.
- Recipients you choose: if your workflow includes such a step, Jira data can go to an email recipient through your Gmail connection, an HTTP address, an AI service (Anthropic, OpenAI or Google Gemini, with your own API key) or a machine where you installed a BrightFlow agent. Their own terms and policies then apply.
- Members of your BrightFlow workspace, depending on their role.
- Our processors, listed below.

| Processor | Task | Country | Data |
| --- | --- | --- | --- |
| Cloudflare, Inc. | Relaying web traffic, security (TLS) | United States and countries with Cloudflare data centers | Data exchanged when you use the Service in a browser |
| Plus Five Five, Inc. (Resend) | Sending BrightFlow's own emails, such as approval requests and failure notices | United States | Recipient's address, subject and body. The title of an approval request can contain issue data if your workflow puts it there |

BrightFlow's servers and database are operated by us in the Republic of Korea.

## 5. How long we keep it

| Data | Period |
| --- | --- |
| Connections and tokens | Until the connection or the workspace is deleted |
| Events read from Jira | 90 days |
| Latest values of issues, kept to detect changes | Until the starting point of the trigger is reset, or the connection or workspace is deleted |
| Workflow runs, including Jira data in them | Until the workflow or the workspace is deleted |
| Calls to AI agents, including Jira data in them | 90 days, or until the AI agent is deleted |
| Request statistics | 400 days, or until the connection is deleted |
| Database backups | Up to 15 days |

## 6. Closed and changed Atlassian accounts

As Atlassian requires, we regularly (every 7 days by default) report to Atlassian the account IDs of the people whose personal data we store and when it was read. Names and email addresses are not sent.

If Atlassian answers that an account was closed or its data changed, we erase the stored name, email address and account ID of that person from events, latest issue values and finished workflow runs. Runs in progress are erased after they end. For closed accounts we keep only an irreversible hash of the account ID, so that we recognise the account if it is read again.

This does not reach text that carries no account ID, such as a name typed into a comment, or content already sent to the recipients in section 4. Contact us to have such data in BrightFlow removed.

## 7. Disconnecting and deleting

- Delete the connection in BrightFlow. Its stored tokens and latest issue values are deleted at once. Events and workflow runs stay for the periods in section 5; delete the workflow to delete its runs.
- Withdraw BrightFlow's access in your Atlassian account settings, under connected apps. BrightFlow can then no longer read or change your site.
- Delete your BrightFlow account on the Account page. Workspaces you were alone in are deleted with their connections, workflows, runs and events.

Deleted data may remain in backups until these are deleted.

## 8. Security

- Tokens and client secrets are encrypted with AES-256-GCM and are not shown on screens, in the API or in logs.
- Connections to Atlassian and to the Service use TLS.
- An authorization can be completed only in the browser that started it, with a one-time value.
- Each workspace is separated from others, access depends on the member's role, and administrative actions are recorded.

## 9. Your rights and contact

You may ask us at any time for access to your personal data, its correction or deletion, or to stop processing it. This also applies if you do not use BrightFlow but your information is in an issue that someone connected; we then handle the request together with the administrator of that workspace.

- Privacy officer: 김세연, Representative of BrightNetworks
- Email: root.seyo@gmail.com

In Korea you can also contact the Privacy Infringement Report Center (privacy.kisa.or.kr, dial 118) or the Personal Information Dispute Mediation Committee (www.kopico.go.kr, 1833-6972).

## 10. Changes

We publish changes on this page with a new version and effective date, and announce material changes in the Service beforehand. If this page and the [Korean version](/atlassian/ko/privacy) differ, the Korean version applies.
