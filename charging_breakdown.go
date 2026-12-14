package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

type chargeGroup struct {
	category                  string
	sessions, metered, priced int
	paired                    int
	added, cost, delta        float64
	pricedKWh, matchedCost    float64
}

func readChargeBreakdown(ctx context.Context, db *sql.DB, w reportWindow, selected, home map[int]bool) (map[int][]chargeGroup, error) {
	rows, err := db.QueryContext(ctx, chargeBreakdownSQL, w.start.UTC(), w.end.UTC(), sqlIDs(selected), sqlIDs(home))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make(map[int][]chargeGroup)
	for rows.Next() {
		var carID int
		var row chargeGroup
		if err := rows.Scan(&carID, &row.category, &row.sessions, &row.metered, &row.priced, &row.paired,
			&row.added, &row.cost, &row.delta, &row.pricedKWh, &row.matchedCost); err != nil {
			return nil, err
		}
		groups[carID] = append(groups[carID], row)
	}
	return groups, rows.Err()
}

const chargeBreakdownSQL = `
WITH bounds AS (
  SELECT $1::timestamp AS lo, $2::timestamp AS hi
), sessions AS (
  SELECT cp.car_id,
         CASE WHEN cp.geofence_id = ANY($4::int[]) THEN 'home'
              WHEN EXISTS (
                SELECT 1 FROM charges ch
                WHERE ch.charging_process_id = cp.id AND ch.charger_power > 0
                  AND ch.fast_charger_type LIKE 'Tesla%'
              ) THEN 'supercharger'
              ELSE 'other' END AS category,
         CASE WHEN cp.charge_energy_added >= 0 THEN cp.charge_energy_added END AS added,
         CASE WHEN cp.charge_energy_used > 0 THEN cp.charge_energy_used END AS used,
         cp.cost,
         extract(epoch FROM least(cp.end_date, b.hi) - greatest(cp.start_date, b.lo))
          / extract(epoch FROM cp.end_date - cp.start_date) AS portion
  FROM charging_processes cp CROSS JOIN bounds b
  WHERE cp.start_date < b.hi AND cp.end_date > b.lo AND cp.end_date > cp.start_date
    AND ($3::int[] IS NULL OR cp.car_id = ANY($3))
), priced AS (
  SELECT *, greatest(added, used) AS billing_kwh,
         CASE WHEN used >= added THEN used - added END AS gap
  FROM sessions
)
SELECT car_id, category, count(*), count(added), count(cost), count(gap),
       coalesce(sum(added * portion), 0)::double precision,
       coalesce(sum(cost * portion), 0)::double precision,
       coalesce(sum(gap * portion), 0)::double precision,
       coalesce(sum(billing_kwh * portion) FILTER (WHERE cost IS NOT NULL AND billing_kwh > 0), 0)::double precision,
       coalesce(sum(cost * portion) FILTER (WHERE cost IS NOT NULL AND billing_kwh > 0), 0)::double precision
FROM priced
GROUP BY car_id, category
ORDER BY car_id, CASE category WHEN 'home' THEN 0 WHEN 'supercharger' THEN 1 ELSE 2 END
`

var chargeCategoryLabels = map[string]string{"home": "家充", "supercharger": "超充", "other": "其他"}

func appendChargeGroups(card *feishuCard, groups []chargeGroup) {
	if len(groups) == 0 {
		return
	}
	card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: "**充电费用拆分**"})
	var total float64
	for _, group := range groups {
		total += group.cost
	}
	for _, group := range groups {
		parts := []string{fmt.Sprintf("%d 次", group.sessions)}
		if group.metered > 0 {
			parts = append(parts, fmt.Sprintf("充入 %.2f kWh", group.added))
		}
		if group.priced > 0 {
			parts = append(parts, fmt.Sprintf("费用 %.2f（%d/%d 次）", group.cost, group.priced, group.sessions))
			if total > 0 {
				parts = append(parts, fmt.Sprintf("已记费用占比 %.1f%%", 100*group.cost/total))
			}
		} else {
			parts = append(parts, "暂无费用")
		}
		if group.pricedKWh > 0 {
			parts = append(parts, fmt.Sprintf("均价 %.2f/kWh", group.matchedCost/group.pricedKWh))
		}
		if group.paired > 0 {
			parts = append(parts, fmt.Sprintf("用电与充入差 %.2f kWh（%d/%d 次）", group.delta, group.paired, group.sessions))
		}
		card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: "**" + chargeCategoryLabels[group.category] + "**　" + strings.Join(parts, " · ")})
	}
}
