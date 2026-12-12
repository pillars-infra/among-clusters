use super::*;

async fn check(url: &str, marker: &str) -> bool {
    let Ok(client) = reqwest::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(std::time::Duration::from_secs(5))
        .build()
    else {
        return false;
    };
    let Ok(response) = client
        .get(url)
        .header("Cache-Control", "no-cache")
        .send()
        .await
    else {
        return false;
    };
    response.status() == 200
        && response
            .headers()
            .get("x-among-service")
            .and_then(|v| v.to_str().ok())
            == Some(marker)
}

pub async fn verify(State(app): State<Arc<App>>, Path(name): Path<String>) -> Result<Json<Value>> {
    if !valid_name(&name, false) {
        return Err(fail(400, "invalid import"));
    }
    let profiles: Value = std::env::var("AMONG_CONSUMER_CHECKS")
        .ok()
        .and_then(|s| serde_json::from_str(&s).ok())
        .ok_or(fail(503, "checks not configured"))?;
    let p = &profiles[&name];
    let uid = p["uid"]
        .as_str()
        .filter(|s| !s.is_empty())
        .ok_or(fail(404, "no bound check"))?;
    let path = format!("{}/{}", app.collection("imports")?, name);
    let obj = app.current(&path).await?;
    let service = obj["spec"]["localServiceName"]
        .as_str()
        .filter(|s| valid_name(s, false))
        .ok_or(fail(409, "invalid service"))?;
    if obj["metadata"]["uid"] != uid
        || obj["metadata"]["generation"].as_u64().is_none()
        || obj["metadata"]["generation"] != p["generation"]
    {
        return Err(fail(409, "stale binding"));
    }
    let port = p["port"]
        .as_u64()
        .filter(|n| (1..=65535).contains(n))
        .ok_or(fail(503, "invalid bound port"))?;
    let url = format!("http://{service}.{}.svc:{port}/healthz", app.namespace);
    let passed = check(&url, uid).await;
    let after = app.current(&path).await?;
    if after["metadata"]["uid"] != uid || after["metadata"]["generation"] != p["generation"] {
        return Err(fail(409, "import changed"));
    }
    Ok(Json(
        json!({"import":name,"generation":p["generation"],"checkedAt":now(),"consumerHTTP":passed,"session":"not_observed","authorization":"not_observed"}),
    ))
}

#[tokio::test]
async fn consumer_requires_marker() {
    for (header, expected) in [("expected", true), ("different", false)] {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}/healthz", listener.local_addr().unwrap());
        let router = Router::new().route(
            "/healthz",
            get(move || async move { [("x-among-service", header)] }),
        );
        let task = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
        assert_eq!(check(&url, "expected").await, expected);
        task.abort();
    }
}
