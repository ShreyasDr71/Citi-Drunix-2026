# Deploying Capital Jaal on one server

The whole network (29 containers, plus the chaincode, the app and Caddy) runs on a single Linux server with HTTPS. This is a demo layout: every organisation shares one host.

## What you need

- A server with **2 vCPUs, 8 GiB of memory and 50 GB of disk**, x86-64, running Ubuntu. The KeyDB image is x86-64 only.
- Inbound ports **80 and 443** open. Nothing else is published: the app's own port listens on loopback, and peers, orderers and databases publish no ports.
- Docker with the Compose plugin.

## First-time server setup

```sh
sudo apt-get update
sudo apt-get install -y docker.io docker-compose-v2 docker-buildx python3
sudo usermod -aG docker ubuntu          # log in again afterwards

# Cap container logs: 29 containers log continuously.
echo '{"log-driver":"json-file","log-opts":{"max-size":"10m","max-file":"3"}}' | sudo tee /etc/docker/daemon.json
sudo systemctl restart docker

# A swap file as a cushion: the stack idles near half of 8 GiB.
sudo fallocate -l 4G /swapfile && sudo chmod 600 /swapfile
sudo mkswap /swapfile && sudo swapon /swapfile
echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
```

## Start it

Put the repository at `/home/ubuntu/capitaljaal`, then:

```sh
cd /home/ubuntu/capitaljaal
deploy/up.sh
```

`deploy/up.sh` builds the images (or pulls them, see below), starts everything, waits for the API to report healthy, and prints the public link. The first run takes several minutes, most of it compiling the Drunix tools.

**The link.** With no hostname configured, the script reads the server's public address from the EC2 metadata service and uses `<address-with-dashes>.sslip.io`, for which Caddy obtains a certificate automatically. A server that is stopped and started again usually gets a new address, so the link changes with it. For a link that never changes, attach an Elastic IP, or point a domain at the server and set `JAAL_SITE` in `/etc/capitaljaal.env`.

**Start at boot.** Install the service once, so a stopped server only needs starting:

```sh
sudo cp deploy/capitaljaal.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable capitaljaal
```

## Settings

Set these in the environment or in `/etc/capitaljaal.env`.

| Setting | Default | Meaning |
|---|---|---|
| `JAAL_SITE` | derived from the public address | Public hostname |
| `JAAL_WRITES_PER_MINUTE` | `60` | Write limit per visitor address |
| `JAAL_IMAGE_PREFIX` | unset (build on the server) | Registry path to pull images from |
| `JAAL_TAG` | `latest` | Image tag to pull |
| `OPENROUTER_API_KEY` | unset (AI explanations off) | Turns on the advisory AI explanations |
| `AI_MODEL` | free Nemotron and Gemma models (see `explain.DefaultModels`) | OpenRouter models for them, comma-separated, first preferred |
| `AI_CALLS_PER_HOUR` | `20` | AI explanations per visitor address per hour |
| `AI_CALLS_PER_DAY` | `300` | AI explanations per day, all visitors together |

## Protections on a public demo

- **Separate workspaces:** every visitor gets their own seeded workspace; one visitor cannot change another's records.
- **Workspace limit:** 30 new workspaces per address per hour.
- **Write limit:** 60 writes per address per minute through the public link; a refused request gets HTTP 429 with `Retry-After`. Requests made on the server to the loopback port are the operator's and are not limited, which is how `verify.py` runs its races.
- **AI spend cap:** AI explanations run only on a click, are cached for 30 minutes, and are capped per address and per day (see Settings).
- **No operations controls:** the app cannot stop or start any container. No container mounts the Docker socket. The failure tests are run by the operator on the server.

## Check it

On the server, from the repository directory:

```sh
make smoke                          # the network: 3-of-4 commits, policy rejection, private data, JSON guard
python3 verify.py --pairs 1000      # scenarios, parity checks, 1,000 contested pairs, failure tests, latency
```

`verify.py`'s failure tests stop and start containers with `docker compose`, so run it where the network was started.

## Stop, restart, wipe

```sh
docker compose -f docker-compose.yml -f docker-compose.deploy.yml stop      # keep everything
deploy/up.sh                                                                # bring it back
JAAL_SITE=x docker compose -f docker-compose.yml -f docker-compose.deploy.yml down -v   # wipe ledger, state and identities
```

Stopping the server itself keeps the disk, so the ledger survives; with the boot service installed, starting the server brings the network back.

## Deploying from GitHub Actions

Two workflows replace building on the server:

- **`images.yml`** builds the three images on every push to `main` and pushes them to the GitHub container registry, tagged by commit and as `latest`.
- **`deploy.yml`** (run by hand) signs in to AWS with OIDC, starts the instance if it is stopped, and runs `deploy/up.sh` on it through SSM Run Command with those images. It opens no SSH port and stores no AWS keys. It can stop the instance afterwards.

`deploy.yml` has not been run against a live account yet. One-time setup:

1. **Instance profile.** The instance needs a role with the AWS-managed policy `AmazonSSMManagedInstanceCore`.
2. **OIDC provider.** In IAM, add the identity provider `token.actions.githubusercontent.com` with audience `sts.amazonaws.com`.
3. **Deploy role.** Create a role that trusts that provider for this repository's `main` branch only, and can do only what the workflow does. Replace the placeholders in capitals.

   Trust policy:

   ```json
   {
     "Version": "2012-10-17",
     "Statement": [{
       "Effect": "Allow",
       "Principal": { "Federated": "arn:aws:iam::ACCOUNT_ID:oidc-provider/token.actions.githubusercontent.com" },
       "Action": "sts:AssumeRoleWithWebIdentity",
       "Condition": {
         "StringEquals": {
           "token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
           "token.actions.githubusercontent.com:sub": "repo:OWNER/REPOSITORY:ref:refs/heads/main"
         }
       }
     }]
   }
   ```

   Permissions policy:

   ```json
   {
     "Version": "2012-10-17",
     "Statement": [
       { "Effect": "Allow", "Action": ["ec2:StartInstances", "ec2:StopInstances"],
         "Resource": "arn:aws:ec2:REGION:ACCOUNT_ID:instance/INSTANCE_ID" },
       { "Effect": "Allow", "Action": "ssm:SendCommand",
         "Resource": ["arn:aws:ec2:REGION:ACCOUNT_ID:instance/INSTANCE_ID",
                      "arn:aws:ssm:REGION::document/AWS-RunShellScript"] },
       { "Effect": "Allow",
         "Action": ["ec2:DescribeInstances", "ssm:DescribeInstanceInformation", "ssm:GetCommandInvocation"],
         "Resource": "*" }
     ]
   }
   ```

4. **Repository variables** (Settings → Secrets and variables → Actions → Variables): `AWS_DEPLOY_ROLE_ARN`, `AWS_REGION` and `JAAL_INSTANCE_ID`.

The workflow passes its own short-lived registry token to the server so it can pull the images. The token appears in the SSM command history and expires when the job ends.

## Cost

On-demand prices in AWS Mumbai, November 2026: an `m7i-flex.large` with a 50 GB gp3 disk and a public address costs about US$2.69 a day running, and about US$0.15 a day stopped (the disk only; an Elastic IP adds US$0.12 a day).
