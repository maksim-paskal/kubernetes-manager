# Scaledown all databases and instances in the account

To reduce monthly bill, this module can scale down AWS RDS and EC2 instances that linked to kubernetes namespace with evening namespace scaledown process.

Add to you kubernetes-manager config:

```yaml
webhooks: 
- provider: aws
  config:
    accesskeyid: accesskeyid
    accesssecretkey: accesssecretkey
    region: us-east-1
  namespace: some-namespace
  cluster: some-cluster
```

this will scale down (and scale up) all databases and instances in the account with tags

```yaml
kubernetes-manager/cluster: some-cluster
kubernetes-manager/namespace: some-namespace
```

## Start retries

AWS can have no free capacity for the instance class in the availability zone
(`InsufficientDBInstanceCapacity` for RDS, `InsufficientInstanceCapacity` for EC2) and databases/instances can be still
stopping after the namespace pause (`IncorrectInstanceState` for EC2). On `start` event the module retries every 20 seconds
(up to 4 minutes) and stops retries if the namespace was paused in the meantime (all deployments and statefulsets have zero
replicas on two checks in a row). If instances and databases are not started, event `start-failed` is sent to other webhooks.

A database in a broken status (`failed`, `storage-full`, `restore-error`, `incompatible-*`,
`inaccessible-encryption-credentials`) can not be started without manual actions, it is reported as an error immediately.

The retries are longer than the shutdown wait of kubernetes-manager (`-backgroundShutdownSeconds`, 60 seconds by default):
if the pod is restarted while waiting for AWS capacity, the start is interrupted and event `start-failed`
("interrupted by restart of kubernetes-manager, start the environment again") is sent.

