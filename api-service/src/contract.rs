use super::*;
use std::collections::BTreeSet;

pub(super) const OPENAPI: &str = include_str!("../../api/openapi.json");

fn manifest() -> Value {
    let doc: Value = serde_json::from_str(OPENAPI).expect("embedded OpenAPI");
    let operations: BTreeSet<_> = doc["paths"]
        .as_object()
        .unwrap()
        .values()
        .flat_map(|methods| methods.as_object().unwrap().values())
        .filter_map(|op| op["operationId"].as_str())
        .collect();
    json!({"product":"among","version":doc["info"]["version"],
        "digest":format!("sha256:{}",hash(OPENAPI)), "operations":operations})
}

pub(super) async fn schema() -> Json<Value> {
    Json(manifest())
}

pub(super) async fn sync(Json(input): Json<Value>) -> Result<Json<Value>> {
    keys(&input, &["product", "version", "digest", "operations"])?;
    if field(&input, "product")? != "among" {
        return Err(fail(400, "wrong product"));
    }
    let digest = field(&input, "digest")?;
    if digest.len() != 71
        || !digest.starts_with("sha256:")
        || !digest[7..]
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
    {
        return Err(fail(400, "invalid contract digest"));
    }
    let previous = input["operations"]
        .as_array()
        .filter(|a| a.len() <= 256)
        .ok_or(fail(400, "invalid operation list"))?;
    let mut known = BTreeSet::new();
    for id in previous {
        let name = id
            .as_str()
            .filter(|s| !s.is_empty() && s.len() <= 128)
            .ok_or(fail(400, "invalid operation ID"))?;
        if !known.insert(name) {
            return Err(fail(400, "duplicate operation ID"));
        }
    }
    let current = manifest();
    let actual: BTreeSet<_> = current["operations"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(Value::as_str)
        .collect();
    let version = field(&input, "version")?;
    let same = current["digest"] == digest;
    if same && (known != actual || current["version"] != version) {
        return Err(fail(409, "inconsistent manifest"));
    }
    let mut result = json!({"manifest":current,"changed":!same,
        "added":actual.difference(&known).collect::<Vec<_>>(),
        "removed":known.difference(&actual).collect::<Vec<_>>()});
    // Preserve exact bytes so that clients can verify the replacement before adoption.
    if !same {
        result["openapiJson"] = json!(OPENAPI);
    }
    Ok(Json(result))
}

pub(super) async fn health(State(app): State<Arc<App>>) -> Result<Json<Value>> {
    let targets = app.targets();
    for (kind, name) in &targets {
        let item = app
            .current(&format!("{}/{}", app.collection(kind)?, name))
            .await?;
        if item["metadata"]["name"] != *name {
            return Err(fail(503, "unexpected owner target"));
        }
    }
    Ok(Json(json!({"api":"ready","targetsRead":targets.len(),
        "controlRead":if targets.is_empty(){"not_configured"}else{"ok"},
        "consumerVerification":"not_run"})))
}

pub(super) async fn exchanges(State(app): State<Arc<App>>) -> Result<Json<Value>> {
    let mut out = json!({"scope":"hub_namespace","consumerVerification":"not_run"});
    for kind in ["imports", "exports", "links"] {
        let Json(list) = resources(State(app.clone()), Path(kind.to_owned())).await?;
        out[kind] = list["items"].clone();
    }
    Ok(Json(out))
}

#[cfg(test)]
mod tests {
    use super::*;
    #[tokio::test]
    async fn schema_round_trip() {
        let mut old = manifest();
        assert_eq!(sync(Json(old.clone())).await.unwrap().0["changed"], false);
        old["operations"] = json!(["retired"]);
        assert_eq!(sync(Json(old.clone())).await.unwrap_err().0, 409);
        old["digest"] = json!(format!("sha256:{}", "0".repeat(64)));
        let result = sync(Json(old.clone())).await.unwrap().0;
        assert_eq!(result["removed"], json!(["retired"]));
        assert!(result["added"].as_array().unwrap().len() >= 9);
        assert_eq!(
            result["manifest"]["digest"],
            format!("sha256:{}", hash(result["openapiJson"].as_str().unwrap()))
        );
        old["url"] = json!("https://untrusted.invalid");
        assert_eq!(sync(Json(old)).await.unwrap_err().0, 400);
    }
}
