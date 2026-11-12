# SolarNetwork Datasource

This plugin provides a data source plugin that allows you to visualize
[datum](https://github.com/SolarNetwork/solarnetwork/wiki/SolarNet-API-global-objects#datum) stream
sample properties in [SolarNetwork](https://solarnetwork.net).

# Requirements

You will need valid SolarNetwork API credentials (a security token). You can manage tokens for your
own SolarNetwork account on the [Security
Tokens](https://data.solarnetwork.net/solaruser/u/sec/auth-tokens) page, or ask your SolarNetwork
integrator for a token to access your data.

# Use

Configure the data source with your SolarNetwork API credentials:

<img alt="SolarNetwork Data Source Plugin configuration" src="img/sn-grafana-datasource-config@2x.png" width="1008">

Then you can configure queries using the data source, filling in the node IDs, source IDs, and metrics
([datum sample](https://github.com/SolarNetwork/solarnetwork/wiki/SolarNet-API-global-objects#datum-samples) properties):

<img alt="SolarNetwork query configuration" src="img/sn-grafana-datasource-query@2x.png" width="1128">

## Data source settings

The following settings are available on the data source:

| Setting | Description                                                              |
| :------ | :----------------------------------------------------------------------- |
| Token   | The SolarNetwork security token ID.                                      |
| Secret  | The SolarNetwork security token secret.                                  |
| Host    | The URL of the SolarNetwork API host. Requests are signed for this host. |
| Proxy   | A URL to send requests to instead of the host, or **No proxy** for none. |
| MQTT    | The SolarFlux URL, used for streaming queries.                           |

The **Host** and **Proxy** URLs can use `https://` or `http://`. A value without a scheme uses
`https://`. Any path in the **Proxy** URL is added in front of the path of each request, for example
`https://query.solarnetwork.net/1m`. Any path in the **Host** URL is ignored.

The **Proxy** setting offers the SolarNetwork caching proxies, and any other URL can be typed in. Choose
**No proxy** to send requests to the **Host** URL.

A data source saved without a **Proxy** setting, such as a provisioned one with no `proxy` in its
`jsonData`, uses the SolarNetwork 10 minute caching proxy. Provision `proxy: ''` for no proxy.

## Query settings

The following settings are available on SolarNetwork queries:

| Setting        | Description                                                                                                                                                                                             |
| :------------- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Node IDs       | The node ID(s) to query. The available IDs for your configured data source credentials will be shown.                                                                                                   |
| Source IDs     | The source ID(s) to query. These can be [patterns](https://github.com/SolarNetwork/solarnetwork/wiki/SolarNet-API-global-objects#wildcard-patterns) or literal source ID values.                        |
| Metrics        | The [datum sample](https://github.com/SolarNetwork/solarnetwork/wiki/SolarNet-API-global-objects#datum-samples) properties to visualize.                                                                |
| Query Type     | The query API to use: [List](https://github.com/SolarNetwork/solarnetwork/wiki/SolarQuery-API#datum-list) or [Reading](https://github.com/SolarNetwork/solarnetwork/wiki/SolarQuery-API#datum-reading). |
| Combining Type | An optional [Combining Type](https://github.com/SolarNetwork/solarnetwork/wiki/SolarQuery-API-enumerated-types#combining-types), supported on the **List** query type.                                  |
| Aggregation    | The aggregation level to query. **Auto** will choose an appropriate value based on the query date range.                                                                                                |
| Reading Type   | For **Reading** query types, the [Reading Type](https://github.com/SolarNetwork/solarnetwork/wiki/SolarQuery-API-enumerated-types#datum-reading-types) to query.                                        |
